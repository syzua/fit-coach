package coach

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// LLM OpenAI 兼容的对话客户端（DeepSeek / 通义 compatible-mode 均适用）。
type LLM struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

func NewLLM(baseURL, apiKey, model string) *LLM {
	if model == "" {
		model = "deepseek-flash"
	}
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	return &LLM{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Model:   model,
		HTTP:    &http.Client{Timeout: 45 * time.Second},
	}
}

func (l *LLM) Enabled() bool { return l != nil && l.APIKey != "" }

func (l *LLM) Label() string {
	if !l.Enabled() {
		return "local"
	}
	return l.Model
}

// Chat 单轮 system + user 对话，返回助手文本。
func (l *LLM) Chat(ctx context.Context, system, user string) (string, error) {
	if !l.Enabled() {
		return "", errors.New("llm not configured")
	}
	body, _ := json.Marshal(map[string]any{
		"model": l.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"temperature": 0.4,
		"stream":      false,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.APIKey)

	resp, err := l.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("llm http %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("llm decode: %w", err)
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return "", errors.New("llm empty response")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

// ToolSpec 暴露给模型的工具定义（OpenAI function calling 的 function 部分）。
type ToolSpec struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// ToolCall 模型返回的一次工具调用：Args 是原始 JSON 字符串（模型可能给空串或非法 JSON）。
type ToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"`
}

// Usage 一次模型调用的 token 用量。多次工具往返累加后就是这次问答的真实成本。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Add 累加用量；total 缺失（个别兼容服务只给分项）时按分项补算。
func (u *Usage) Add(o Usage) {
	u.PromptTokens += o.PromptTokens
	u.CompletionTokens += o.CompletionTokens
	if o.TotalTokens > 0 {
		u.TotalTokens += o.TotalTokens
	} else {
		u.TotalTokens += o.PromptTokens + o.CompletionTokens
	}
}

// ChatResult 一轮对话的结果：要么是正文，要么是要调用的工具。
type ChatResult struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
}

// ChatStream 流式调用 /chat/completions（SSE），支持 function calling：
// 正文增量通过 onDelta 实时回调，tool_calls 增量按 index 聚合后整体返回。
func (l *LLM) ChatStream(ctx context.Context, messages []map[string]any, tools []ToolSpec, onDelta func(string)) (ChatResult, error) {
	if !l.Enabled() {
		return ChatResult{}, errors.New("llm not configured")
	}
	payload := map[string]any{
		"model":       l.Model,
		"messages":    messages,
		"temperature": 0.3,
		"stream":      true,
		// 流式响应默认不带 usage，显式要一次：最后一个 chunk 会多出 usage 字段（choices 为空）
		"stream_options": map[string]any{"include_usage": true},
	}
	if len(tools) > 0 {
		defs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  params,
				},
			})
		}
		payload["tools"] = defs
		payload["tool_choice"] = "auto"
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.APIKey)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := l.HTTP.Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<19))
		return ChatResult{}, fmt.Errorf("llm http %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}

	type partial struct {
		id   string
		name string
		args strings.Builder
	}
	calls := map[int]*partial{}
	var order []int
	var content strings.Builder
	var finish string
	var usage Usage

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *Usage `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		// usage 是独立的一帧（choices 为空），必须在过滤空 choices 之前收下
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		ch := chunk.Choices[0]
		if ch.Delta.Content != "" {
			content.WriteString(ch.Delta.Content)
			if onDelta != nil {
				onDelta(ch.Delta.Content)
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			p := calls[tc.Index]
			if p == nil {
				p = &partial{}
				calls[tc.Index] = p
				order = append(order, tc.Index)
			}
			if tc.ID != "" {
				p.id = tc.ID
			}
			if p.name == "" {
				p.name = tc.Function.Name
			}
			p.args.WriteString(tc.Function.Arguments)
		}
		if ch.FinishReason != "" {
			finish = ch.FinishReason
		}
	}
	if err := sc.Err(); err != nil {
		return ChatResult{}, err
	}
	sort.Ints(order)
	res := ChatResult{Content: strings.TrimSpace(content.String()), FinishReason: finish, Usage: usage}
	for _, i := range order {
		p := calls[i]
		id := p.id
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		res.ToolCalls = append(res.ToolCalls, ToolCall{ID: id, Name: p.name, Args: p.args.String()})
	}
	if res.Content == "" && len(res.ToolCalls) == 0 {
		return ChatResult{}, errors.New("llm empty response")
	}
	return res, nil
}
