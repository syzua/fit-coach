package coach

import (
	"context"
	"embed"
	"io/fs"
	"math"
	"sort"
	"strings"
)

//go:embed kb/*.md
var kbFS embed.FS

// kb/ 下的每个 markdown 文档是一篇知识库；按 "## " 小节切块，超长再按字数滑窗切。
const (
	maxChunkRunes = 320
	overlapRunes  = 60
)

type Chunk struct {
	Doc     string
	Heading string
	Content string
	Vector  []float32
}

type Hit struct {
	Doc     string  `json:"doc"`
	Heading string  `json:"heading"`
	Content string  `json:"content"`
	Score   float64 `json:"score"` // 融合分：vecW*余弦 + kwW*关键词覆盖率，只用于排序
	Vec     float64 `json:"-"`     // 向量余弦
	KW      float64 `json:"-"`     // 关键词覆盖率（已剔除疑问词/停用词）
}

type draft struct{ doc, heading, content string }

// ChunkDocs 读取内嵌知识库，切块并向量化。
func ChunkDocs(ctx context.Context, emb Embedder) ([]Chunk, error) {
	entries, err := fs.ReadDir(kbFS, "kb")
	if err != nil {
		return nil, err
	}
	var drafts []draft
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		b, err := kbFS.ReadFile("kb/" + e.Name())
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, splitMarkdown(string(b))...)
	}
	texts := make([]string, len(drafts))
	for i, d := range drafts {
		texts[i] = d.doc + " · " + d.heading + "\n" + d.content
	}
	vecs, err := emb.Embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	chunks := make([]Chunk, len(drafts))
	for i, d := range drafts {
		var v []float32
		if i < len(vecs) {
			v = vecs[i]
		}
		chunks[i] = Chunk{Doc: d.doc, Heading: d.heading, Content: d.content, Vector: v}
	}
	return chunks, nil
}

// splitMarkdown 解析 "# 文档标题" 与 "## 小节标题"，返回若干切片。
func splitMarkdown(raw string) []draft {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	doc := ""
	type section struct {
		heading string
		body    []string
	}
	var sections []section
	cur := section{}
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "# ") {
			doc = strings.TrimSpace(strings.TrimPrefix(t, "# "))
			continue
		}
		if strings.HasPrefix(t, "## ") {
			sections = append(sections, cur)
			cur = section{heading: strings.TrimSpace(strings.TrimPrefix(t, "## "))}
			continue
		}
		cur.body = append(cur.body, ln)
	}
	sections = append(sections, cur)

	var out []draft
	for _, s := range sections {
		text := strings.TrimSpace(strings.Join(s.body, "\n"))
		if text == "" {
			continue
		}
		heading := s.heading
		if heading == "" {
			heading = doc
		}
		for _, piece := range splitLen(text, maxChunkRunes, overlapRunes) {
			out = append(out, draft{doc: doc, heading: heading, content: piece})
		}
	}
	return out
}

func splitLen(text string, max, overlap int) []string {
	r := []rune(text)
	if len(r) <= max {
		return []string{text}
	}
	var out []string
	step := max - overlap
	if step <= 0 {
		step = max
	}
	for start := 0; start < len(r); start += step {
		end := start + max
		if end > len(r) {
			end = len(r)
		}
		if piece := strings.TrimSpace(string(r[start:end])); piece != "" {
			out = append(out, piece)
		}
		if end == len(r) {
			break
		}
	}
	return out
}

// 相关性门控（拒答规则）：一条命中要同时满足下面任意一条才算数，否则视为「知识库答不了」：
//
//  1. 关键词覆盖率高：KW >= KeywordGate（疑问词/停用词不计入覆盖）
//  2. 向量余弦高：Vec >= VectorGate（给「换个说法但语义很近」的问题兜底）
//
// 为什么不直接卡融合分：本地哈希向量对域外问题也有 0.1~0.3 的余弦噪声底，融合分在
// 「误答」和「误拒」之间没有干净的分界（见 cmd/eval 的门控扫描）。改成看分量后，
// 域外问题既没有实词命中、余弦也上不去，而口语化提问（如「深蹲重量上不去怎么办」）
// 虽然融合分只有 0.19，但关键词覆盖 0.25 能正常命中。
// 换远程 embedding 模型后余弦整体上移，VectorGate 需要重新标定。
const (
	KeywordGate = 0.22
	VectorGate  = 0.35
)

// Retriever 混合检索：默认 0.6 向量余弦 + 0.4 关键词覆盖率，权重与门控可配置（评测时做对比）。
type Retriever struct {
	chunks     []Chunk
	emb        Embedder
	vecW, kwW  float64
	kwGate     float64
	vectorGate float64
}

func NewRetriever(chunks []Chunk, emb Embedder) *Retriever {
	return NewRetrieverWithWeights(chunks, emb, 0.6, 0.4)
}

func NewRetrieverWithWeights(chunks []Chunk, emb Embedder, vecW, kwW float64) *Retriever {
	return &Retriever{chunks: chunks, emb: emb, vecW: vecW, kwW: kwW, kwGate: KeywordGate, vectorGate: VectorGate}
}

// WithGate 复制一个使用自定义门控的检索器（评测扫描用，不影响线上默认值）。
func (r *Retriever) WithGate(kwGate, vectorGate float64) *Retriever {
	cp := *r
	cp.kwGate = kwGate
	cp.vectorGate = vectorGate
	return &cp
}

// Relevant 判断一条命中是否过门控。
func (r *Retriever) Relevant(h Hit) bool {
	return h.KW >= r.kwGate || h.Vec >= r.vectorGate
}

// SearchRelevant 检索并过滤掉没过门控的结果，返回最多 k 条。线上调用方统一用这个。
func (r *Retriever) SearchRelevant(ctx context.Context, query string, k int) []Hit {
	if r == nil || k <= 0 {
		return nil
	}
	raw := r.Search(ctx, query, k*3+2)
	out := make([]Hit, 0, k)
	for _, h := range raw {
		if r.Relevant(h) {
			out = append(out, h)
			if len(out) == k {
				break
			}
		}
	}
	return out
}

func (r *Retriever) Len() int { return len(r.chunks) }

func (r *Retriever) Search(ctx context.Context, query string, k int) []Hit {
	if r == nil || len(r.chunks) == 0 || k <= 0 {
		return nil
	}
	vecs, err := r.emb.Embed(ctx, []string{query})
	if err != nil || len(vecs) == 0 {
		return nil
	}
	q := vecs[0]
	qTokens := tokenSet(query)

	type scored struct {
		idx     int
		val     float64
		cos, kw float64
	}
	all := make([]scored, 0, len(r.chunks))
	for i, c := range r.chunks {
		cos := cosine(q, c.Vector)
		kw := keywordScore(qTokens, c.Heading+" "+c.Content)
		v := r.vecW*cos + r.kwW*kw
		if v > 0.04 {
			all = append(all, scored{idx: i, val: v, cos: cos, kw: kw})
		}
	}
	sort.Slice(all, func(a, b int) bool { return all[a].val > all[b].val })
	if len(all) > k {
		all = all[:k]
	}
	hits := make([]Hit, 0, len(all))
	for _, s := range all {
		c := r.chunks[s.idx]
		hits = append(hits, Hit{
			Doc:     c.Doc,
			Heading: c.Heading,
			Content: c.Content,
			Score:   round3(s.val),
			Vec:     round3(s.cos),
			KW:      round3(s.kw),
		})
	}
	return hits
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

func tokenSet(s string) map[string]struct{} {
	m := make(map[string]struct{}, 24)
	for _, tk := range tokens(s) {
		m[tk] = struct{}{}
	}
	return m
}

func keywordScore(qTokens map[string]struct{}, text string) float64 {
	if len(qTokens) == 0 {
		return 0
	}
	lower := strings.ToLower(text)
	hed := 0
	for tk := range qTokens {
		if strings.Contains(lower, tk) {
			hed++
		}
	}
	return float64(hed) / float64(len(qTokens))
}

func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
