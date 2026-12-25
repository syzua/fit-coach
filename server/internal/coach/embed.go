package coach

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// Embedder 文本向量化。默认本地哈希实现（无需 key），配置 EMBED_API_KEY 后走远程 embedding。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Label() string
}

// ---- 本地哈希向量：中文字符二元组 + 英文/数字词，FNV 哈希到 256 维并归一化 ----

const LocalDim = 256

type LocalEmbedder struct{}

func NewLocalEmbedder() *LocalEmbedder { return &LocalEmbedder{} }

func (e *LocalEmbedder) Label() string { return "local-hash-256" }

func (e *LocalEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = localVector(t)
	}
	return out, nil
}

// tokens 中文按二元组切，英文/数字按整词切，其余字符作分隔符；疑问词/停用词不作为特征。
// 不剔除的话，标题里的「怎么分配」「每天吃多少」会让「红烧肉怎么做」「比特币多少钱」这类
// 域外问题也蹭到关键词分和向量相似度，拒答就守不住了（评测集里实测过）。
func tokens(s string) []string {
	raw := rawTokens(s)
	out := make([]string, 0, len(raw))
	for _, tk := range raw {
		if _, skip := stopTokens[tk]; skip {
			continue
		}
		out = append(out, tk)
	}
	return out
}

var stopTokens = map[string]struct{}{
	// 中文疑问词/虚词二元组
	"怎么": {}, "怎样": {}, "如何": {}, "什么": {}, "为什": {}, "哪些": {}, "哪个": {}, "哪种": {},
	"多少": {}, "多久": {}, "多长": {}, "是否": {}, "可以": {}, "需要": {}, "应该": {}, "一次": {},
	"比较": {}, "时候": {}, "还是": {}, "请问": {}, "帮我": {}, "我们": {}, "我的": {}, "你的": {},
	"这个": {}, "那个": {}, "有没": {}, "没有": {}, "是不": {}, "不是": {}, "能多": {}, "要不": {},
	"的话": {}, "了吗": {}, "的吗": {}, "好不": {}, "一般": {}, "大概": {}, "具体": {}, "到底": {},
	// 英文停用词
	"a": {}, "an": {}, "the": {}, "is": {}, "are": {}, "to": {}, "of": {}, "and": {}, "or": {},
	"how": {}, "what": {}, "why": {}, "when": {}, "which": {}, "i": {}, "my": {}, "can": {},
	"should": {}, "do": {}, "does": {}, "it": {}, "in": {}, "on": {}, "for": {},
}

func rawTokens(s string) []string {
	s = strings.ToLower(s)
	var toks []string
	var han []rune
	var word []rune
	flushHan := func() {
		for i := 0; i+1 < len(han); i++ {
			toks = append(toks, string(han[i:i+2]))
		}
		han = han[:0]
	}
	flushWord := func() {
		if len(word) > 0 {
			toks = append(toks, string(word))
			word = word[:0]
		}
	}
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word = append(word, r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return toks
}

func localVector(text string) []float32 {
	v := make([]float32, LocalDim)
	for _, tk := range tokens(text) {
		h := fnv.New32a()
		h.Write([]byte(tk))
		v[int(h.Sum32()%LocalDim)]++
	}
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum > 0 {
		n := float32(math.Sqrt(sum))
		for i := range v {
			v[i] /= n
		}
	}
	return v
}

// ---- 远程 embedding：OpenAI 兼容 /embeddings（通义 compatible-mode 默认） ----

type RemoteEmbedder struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

func NewRemoteEmbedder(baseURL, apiKey, model string) *RemoteEmbedder {
	if model == "" {
		model = "text-embedding-v3"
	}
	return &RemoteEmbedder{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Model:   model,
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (e *RemoteEmbedder) Label() string { return "remote:" + e.Model }

func (e *RemoteEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	const batch = 10 // 通义 text-embedding-v3 单次最多 10 条
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += batch {
		end := start + batch
		if end > len(texts) {
			end = len(texts)
		}
		body, _ := json.Marshal(map[string]any{"model": e.Model, "input": texts[start:end]})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL+"/embeddings", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+e.APIKey)
		resp, err := e.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("embedding http %d: %s", resp.StatusCode, truncate(string(raw), 200))
		}
		var parsed struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("embedding decode: %w", err)
		}
		if len(parsed.Data) != end-start {
			return nil, fmt.Errorf("embedding count mismatch: got %d want %d", len(parsed.Data), end-start)
		}
		part := make([][]float32, end-start)
		for _, d := range parsed.Data {
			if d.Index < 0 || d.Index >= len(part) {
				return nil, fmt.Errorf("embedding bad index %d", d.Index)
			}
			part[d.Index] = d.Embedding
		}
		out = append(out, part...)
	}
	return out, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
