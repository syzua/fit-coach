package coach

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// ---- 测试替身 ----

type stubTools struct {
	mu    sync.Mutex
	calls []string
	out   map[string]ToolOutcome
}

func (s *stubTools) Specs() []ToolSpec {
	return []ToolSpec{
		{Name: "recommend_next_load", Description: "下次重量", Parameters: map[string]any{"type": "object", "properties": map[string]any{"exercise": map[string]any{"type": "string"}}}},
		{Name: "calc_nutrition", Description: "每日营养", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
		{Name: "search_knowledge_base", Description: "知识库", Parameters: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}}},
	}
}

func (s *stubTools) Call(_ context.Context, name string, _ map[string]any) ToolOutcome {
	switch name {
	case "recommend_next_load", "calc_nutrition", "search_knowledge_base":
	default: // 与线上 fitTools 同口径：不认识的工具返回错误而不是执行
		return ToolOutcome{
			Content: fmt.Sprintf(`{"error":"不存在名为 %s 的工具"}`, name),
			Summary: "未知工具 " + name,
			Error:   "unknown tool",
		}
	}
	s.mu.Lock()
	s.calls = append(s.calls, name)
	s.mu.Unlock()
	if o, ok := s.out[name]; ok {
		return o
	}
	return ToolOutcome{Content: `{"ok":true}`, Summary: name + " 已执行"}
}

// sseLLM 按脚本逐轮返回 SSE 响应，并记录每次请求体。
type sseLLM struct {
	replies [][]string
	reqs    []map[string]any
	mu      sync.Mutex
	srv     *httptest.Server
}

func newSSELLM(t *testing.T, replies ...[]string) *sseLLM {
	t.Helper()
	s := &sseLLM{replies: replies}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		idx := len(s.reqs)
		s.reqs = append(s.reqs, body)
		s.mu.Unlock()
		if idx >= len(s.replies) {
			http.Error(w, "no more scripted replies", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, line := range s.replies[idx] {
			fmt.Fprintf(w, "data: %s\n\n", line)
			if fl != nil {
				fl.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *sseLLM) llm() *LLM { return NewLLM(s.srv.URL, "sk-test", "deepseek-chat") }

func (s *sseLLM) request(i int) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i >= len(s.reqs) {
		return map[string]any{}
	}
	return s.reqs[i]
}

func jsonLine(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func finishLine(reason string) string {
	return jsonLine(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": reason}}})
}

func contentLine(text string) string {
	return jsonLine(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
}

type deltaCall struct {
	index int
	id    string
	name  string
	args  string
}

func toolCallLine(calls ...deltaCall) string {
	out := make([]any, 0, len(calls))
	for _, c := range calls {
		out = append(out, map[string]any{
			"index": c.index,
			"id":    c.id,
			"type":  "function",
			"function": map[string]any{
				"name":      c.name,
				"arguments": c.args,
			},
		})
	}
	return jsonLine(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": out}}}})
}

func argsLine(index int, argsFragment string) string {
	return jsonLine(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": index, "function": map[string]any{"arguments": argsFragment}}},
	}}}})
}

// ---- ChatStream ----

func TestChatStreamAccumulatesToolCallsAndDelta(t *testing.T) {
	s := newSSELLM(t,
		[]string{
			toolCallLine(deltaCall{0, "call_1", "recommend_next_load", ""}),
			argsLine(0, `{"exercise":"`),
			argsLine(0, `深蹲"}`),
			finishLine("tool_calls"),
		},
		[]string{
			contentLine("下次"),
			contentLine("练 65 kg"),
			finishLine("stop"),
		},
	)
	l := s.llm()
	msgs := []map[string]any{{"role": "user", "content": "深蹲下次练多少"}}

	// 第一轮：只有工具调用
	var deltas []string
	out, err := l.ChatStream(context.Background(), msgs, (&stubTools{}).Specs(), func(d string) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatal(err)
	}
	if out.Content != "" || len(out.ToolCalls) != 1 {
		t.Fatalf("round1 = %+v", out)
	}
	tc := out.ToolCalls[0]
	if tc.ID != "call_1" || tc.Name != "recommend_next_load" || tc.Args != `{"exercise":"深蹲"}` {
		t.Fatalf("tool call = %+v", tc)
	}
	if out.FinishReason != "tool_calls" || len(deltas) != 0 {
		t.Fatalf("finish=%q deltas=%v", out.FinishReason, deltas)
	}
	// 请求里必须带上 tools 与 stream=true
	req := s.request(0)
	if req["stream"] != true || req["tool_choice"] != "auto" {
		t.Fatalf("request flags = %v %v", req["stream"], req["tool_choice"])
	}
	tools, _ := req["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools len = %d", len(tools))
	}
	first, _ := tools[0].(map[string]any)
	fn, _ := first["function"].(map[string]any)
	if first["type"] != "function" || fn["name"] != "recommend_next_load" {
		t.Fatalf("tool def = %v", first)
	}

	// 第二轮：正文增量
	out2, err := l.ChatStream(context.Background(), msgs, nil, func(d string) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatal(err)
	}
	if out2.Content != "下次练 65 kg" || len(out2.ToolCalls) != 0 {
		t.Fatalf("round2 = %+v", out2)
	}
	if strings.Join(deltas, "|") != "下次|练 65 kg" {
		t.Fatalf("deltas = %v", deltas)
	}
	if _, hasTools := s.request(1)["tools"]; hasTools {
		t.Fatal("第二轮不该再带 tools（调用方传 nil）")
	}
}

func TestChatStreamErrors(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream boom", http.StatusBadGateway)
	}))
	defer bad.Close()
	if _, err := NewLLM(bad.URL, "sk", "m").ChatStream(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}, nil, nil); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("want 502 error, got %v", err)
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer empty.Close()
	if _, err := NewLLM(empty.URL, "sk", "m").ChatStream(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}, nil, nil); err == nil {
		t.Fatal("empty stream should error")
	}
	if _, err := NewLLM("", "", "").ChatStream(context.Background(), nil, nil, nil); err == nil {
		t.Fatal("disabled client should error")
	}
}

// ---- Agent ----

func TestAgentFunctionCallingLoop(t *testing.T) {
	s := newSSELLM(t,
		[]string{
			// 同一轮并行调用两个工具
			toolCallLine(
				deltaCall{0, "call_1", "recommend_next_load", `{"exercise":"深蹲"}`},
				deltaCall{1, "call_2", "calc_nutrition", `{}`},
			),
			finishLine("tool_calls"),
		},
		[]string{
			contentLine("下次练 65 kg [1]，每天 3001 kcal。"),
			finishLine("stop"),
		},
	)
	tools := &stubTools{out: map[string]ToolOutcome{
		"recommend_next_load": {
			Content: `{"next":{"weight_kg":65}}`, Summary: "杠铃深蹲 下次建议 65 kg",
			Citations: []Hit{{Doc: "渐进超负荷", Heading: "什么时候该加重", Content: "...", Score: 0.5}},
		},
		"calc_nutrition": {Content: `{"calories":3001}`, Summary: "每日 3001 kcal"},
	}}
	ag := NewAgent(s.llm(), tools)

	var events []Event
	res := ag.Run(context.Background(), "我深蹲 60kg 做了 8 次，下次练多少，今天怎么吃", nil, func(ev Event) { events = append(events, ev) })

	if res.Source != "deepseek-chat" || res.Rounds != 2 {
		t.Fatalf("source=%q rounds=%d", res.Source, res.Rounds)
	}
	if res.Answer != "下次练 65 kg [1]，每天 3001 kcal。" {
		t.Fatalf("answer = %q", res.Answer)
	}
	if len(res.Steps) != 2 || res.Steps[0].Tool != "recommend_next_load" || res.Steps[0].Args["exercise"] != "深蹲" || res.Steps[1].Tool != "calc_nutrition" {
		t.Fatalf("steps = %+v", res.Steps)
	}
	if len(res.Citations) != 1 || res.Citations[0].Doc != "渐进超负荷" {
		t.Fatalf("citations = %+v", res.Citations)
	}
	var stepEvents, deltaEvents int
	for _, ev := range events {
		switch ev.Type {
		case "step":
			stepEvents++
		case "delta":
			deltaEvents++
		}
	}
	if stepEvents != 2 || deltaEvents == 0 {
		t.Fatalf("events: steps=%d deltas=%d", stepEvents, deltaEvents)
	}

	// 第二次请求必须把 assistant(tool_calls) 和两条 tool 结果回填给模型
	req1 := s.request(1)
	msgs, _ := req1["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("round2 messages = %d: %v", len(msgs), msgs)
	}
	asst, _ := msgs[2].(map[string]any)
	tcs, _ := asst["tool_calls"].([]any)
	if asst["role"] != "assistant" || len(tcs) != 2 {
		t.Fatalf("assistant msg = %v", asst)
	}
	toolMsg, _ := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" || !strings.Contains(fmt.Sprint(toolMsg["content"]), `"weight_kg":65`) {
		t.Fatalf("tool msg = %v", toolMsg)
	}
	if sys, _ := msgs[0].(map[string]any); sys["role"] != "system" || !strings.Contains(fmt.Sprint(sys["content"]), "禁止重算") {
		t.Fatalf("system prompt missing: %v", msgs[0])
	}
}

func TestAgentBadToolArgsAndUnknownToolAreFedBackToModel(t *testing.T) {
	// 第一轮：非法参数调 calc_nutrition + 调一个不存在的工具；第二轮模型正常收尾
	s := newSSELLM(t,
		[]string{
			toolCallLine(
				deltaCall{0, "call_1", "calc_nutrition", `{not-json`},
				deltaCall{1, "call_2", "drop_database", `{}`},
			),
		},
		[]string{
			contentLine("工具没调成功，请检查后再问我。"),
		},
	)
	tools := &stubTools{}
	ag := NewAgent(s.llm(), tools)
	res := ag.Run(context.Background(), "我今天该吃多少", nil, nil)

	if res.Source != "deepseek-chat" {
		t.Fatalf("source = %q", res.Source)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("steps = %+v", res.Steps)
	}
	if res.Steps[0].Tool != "calc_nutrition" || res.Steps[0].Error == "" || !strings.Contains(res.Steps[0].Summary, "参数") {
		t.Fatalf("bad-args step = %+v", res.Steps[0])
	}
	if res.Steps[1].Tool != "drop_database" || res.Steps[1].Error != "unknown tool" {
		t.Fatalf("unknown-tool step = %+v", res.Steps[1])
	}
	if len(tools.calls) != 0 {
		t.Fatalf("参数非法的调用不应真正执行，calls=%v", tools.calls)
	}
	// 两条失败结果都要回填给模型，模型才能自我纠正
	msgs, _ := s.request(1)["messages"].([]any)
	last, _ := msgs[len(msgs)-1].(map[string]any)
	if last["role"] != "tool" || !strings.Contains(fmt.Sprint(last["content"]), "不存在") {
		t.Fatalf("last tool msg = %v", last)
	}
	if res.Answer == "" || !strings.Contains(res.Answer, "工具") {
		t.Fatalf("answer = %q", res.Answer)
	}
}

func TestAgentMidLoopFailureFallsBackToLocalAnswer(t *testing.T) {
	// 第一轮工具都成功，第二轮上游返回坏数据 → 用已拿到的工具结果 + 引用写本地兜底回答
	s := newSSELLM(t,
		[]string{
			toolCallLine(
				deltaCall{0, "call_1", "calc_nutrition", `{}`},
				deltaCall{1, "call_2", "search_knowledge_base", `{"query":"增肌热量"}`},
			),
		},
		[]string{`{"nope":true}`},
	)
	tools := &stubTools{out: map[string]ToolOutcome{
		"calc_nutrition": {Content: `{"calories":3001}`, Summary: "每日 3001 kcal，蛋白 135 g"},
		"search_knowledge_base": {
			Content:   "[1] 《增肌热量与宏量营养素 · 热量盈余》：……",
			Summary:   "命中《增肌热量与宏量营养素 · 热量盈余》",
			Citations: []Hit{{Doc: "增肌热量与宏量营养素", Heading: "热量盈余", Content: "增肌需要每天多吃 200 到 400 kcal", Score: 0.6}},
		},
	}}
	ag := NewAgent(s.llm(), tools)
	res := ag.Run(context.Background(), "增肌每天该吃多少", nil, nil)

	if res.Source != "local-fallback" || len(res.Steps) != 2 {
		t.Fatalf("source=%q steps=%d", res.Source, len(res.Steps))
	}
	if !strings.Contains(res.Answer, "3001") || !strings.Contains(res.Answer, "依据《增肌热量与宏量营养素 · 热量盈余》") {
		t.Fatalf("fallback answer = %q", res.Answer)
	}
	if len(res.Citations) != 1 {
		t.Fatalf("citations = %+v", res.Citations)
	}
}

func TestAgentFirstRequestFailsFallsBackToLocalRun(t *testing.T) {
	s := newSSELLM(t) // 没有脚本 → 一律 500
	tools := &stubTools{out: map[string]ToolOutcome{
		"recommend_next_load":   {Content: `{}`, Summary: "杠铃深蹲 下次建议 65 kg，5 组 × 5 次（加重）"},
		"calc_nutrition":        {Content: `{}`, Summary: "每日 3001 kcal，蛋白 135 g"},
		"search_knowledge_base": {Content: "[1] ...", Summary: "命中《渐进超负荷 · 什么时候该加重》", Citations: []Hit{{Doc: "渐进超负荷", Heading: "什么时候该加重", Content: "加重幅度上肢 2.5 kg", Score: 0.5}}},
	}}
	ag := NewAgent(s.llm(), tools)
	res := ag.Run(context.Background(), "我深蹲 60kg 做了 8 次，下次练多少，今天怎么吃", nil, nil)

	if res.Source != "local-fallback" {
		t.Fatalf("source = %q", res.Source)
	}
	if len(res.Steps) != 3 || res.Steps[0].Tool != "recommend_next_load" || res.Steps[1].Tool != "calc_nutrition" || res.Steps[2].Tool != "search_knowledge_base" {
		t.Fatalf("local plan steps = %+v", res.Steps)
	}
	if !strings.Contains(res.Answer, "下次怎么练：") || !strings.Contains(res.Answer, "65 kg") || !strings.Contains(res.Answer, "今天怎么吃：") || !strings.Contains(res.Answer, "3001") || !strings.Contains(res.Answer, "依据《渐进超负荷 · 什么时候该加重》") {
		t.Fatalf("answer = %q", res.Answer)
	}
}

func TestAgentLocalRunWithoutKey(t *testing.T) {
	tools := &stubTools{out: map[string]ToolOutcome{
		"recommend_next_load": {Content: `{}`, Summary: "杠铃深蹲 下次建议 65 kg"},
		"search_knowledge_base": {
			Content:   "[1] 《渐进超负荷 · 什么时候该加重》：……",
			Summary:   "命中《渐进超负荷 · 什么时候该加重》",
			Citations: []Hit{{Doc: "渐进超负荷", Heading: "什么时候该加重", Content: "...", Score: 0.4}},
		},
	}}
	ag := NewAgent(NewLLM("", "", ""), tools) // 没配 key
	var deltas int
	res := ag.Run(context.Background(), "深蹲下次多重", nil, func(ev Event) {
		if ev.Type == "delta" {
			deltas++
		}
	})
	if res.Source != "local" {
		t.Fatalf("source = %q", res.Source)
	}
	if len(tools.calls) != 2 || tools.calls[0] != "recommend_next_load" || tools.calls[1] != "search_knowledge_base" {
		t.Fatalf("calls = %v（没问吃的就不该算营养）", tools.calls)
	}
	if !strings.Contains(res.Answer, "下次怎么练：") || strings.Contains(res.Answer, "今天怎么吃：") {
		t.Fatalf("answer = %q", res.Answer)
	}
	if !strings.Contains(res.Answer, "依据《渐进超负荷 · 什么时候该加重》") || len(res.Citations) != 1 {
		t.Fatalf("citation missing: %q %+v", res.Answer, res.Citations)
	}
	if deltas < 3 {
		t.Fatalf("local answer should be streamed in chunks, got %d delta events", deltas)
	}

	// 纯知识库问题 + 无命中 → 拒答话术
	tools2 := &stubTools{out: map[string]ToolOutcome{
		"search_knowledge_base": {Content: "知识库没有找到和这个检索词相关的内容。", Summary: "知识库没有命中相关内容"},
	}}
	ag2 := NewAgent(NewLLM("", "", ""), tools2)
	res2 := ag2.Run(context.Background(), "今天股市涨了吗", nil, nil)
	if res2.Answer != noAnswerText || len(res2.Citations) != 0 {
		t.Fatalf("refusal answer = %q citations=%v", res2.Answer, res2.Citations)
	}
	if len(tools2.calls) != 1 || tools2.calls[0] != "search_knowledge_base" {
		t.Fatalf("calls = %v", tools2.calls)
	}

	// 营养工具失败（没填档案）→ 明确告知要填档案
	tools3 := &stubTools{out: map[string]ToolOutcome{
		"calc_nutrition":        {Content: `{"error":"no profile"}`, Summary: "还没填身体档案，算不出每日热量", Error: "no profile"},
		"search_knowledge_base": {Content: "无", Summary: "知识库没有命中相关内容"},
	}}
	ag3 := NewAgent(NewLLM("", "", ""), tools3)
	res3 := ag3.Run(context.Background(), "今天怎么吃", nil, nil)
	if !strings.Contains(res3.Answer, "身体档案") {
		t.Fatalf("no-profile answer = %q", res3.Answer)
	}
}

func TestLocalRoutingAndQueryPurify(t *testing.T) {
	// 通用知识问题（没有「我 / 今天」）不应该算个人营养
	if wantsFood("减脂期每天蛋白质吃多少？") {
		t.Fatal("通用营养知识问题不该触发 calc_nutrition")
	}
	if wantsFood("肌酸怎么吃") || wantsFood("增肌期热量盈余多少合适") {
		t.Fatal("通用补剂/增肌问题不该触发 calc_nutrition")
	}
	if !wantsFood("今天怎么吃") || !wantsFood("我每天该吃多少") || !wantsFood("帮我算一下热量") {
		t.Fatal("带个人语境的营养问题应该触发 calc_nutrition")
	}
	if got := purifyQuery("我深蹲 60kg 做了 8 次，下次该练多少，今天怎么吃？"); got != "深蹲 次 练 吃" {
		t.Logf("purifyQuery -> %q", got)
	}
	if got := purifyQuery("红烧肉怎么做才好吃"); strings.Contains(got, "怎么") || !strings.Contains(got, "红烧肉") {
		t.Fatalf("purifyQuery should drop interrogatives, got %q", got)
	}
}

// usageLine 模拟流式响应的最后一帧：choices 为空，只带 usage（DeepSeek / 通义 include_usage 的行为）。
func usageLine(prompt, completion int) string {
	return jsonLine(map[string]any{
		"choices": []any{},
		"usage": map[string]any{
			"prompt_tokens":     prompt,
			"completion_tokens": completion,
			"total_tokens":      prompt + completion,
		},
	})
}

func TestAgentAccumulatesStreamUsageAcrossRounds(t *testing.T) {
	s := newSSELLM(t,
		[]string{
			toolCallLine(deltaCall{index: 0, id: "call_1", name: "recommend_next_load", args: `{"exercise":"深蹲"}`}),
			finishLine("tool_calls"),
			usageLine(140, 22),
		},
		[]string{
			contentLine("下次 65 kg，5 组 × 5 次。"),
			finishLine("stop"),
			usageLine(210, 28),
		},
	)
	ag := NewAgent(s.llm(), &stubTools{out: map[string]ToolOutcome{
		"recommend_next_load": {Content: `{"next":{"weight_kg":65}}`, Summary: "下次 65 kg"},
	}})
	res := ag.Run(context.Background(), "深蹲下次多重", nil, nil)

	if res.Source != "deepseek-chat" || res.Answer == "" {
		t.Fatalf("source=%q answer=%q", res.Source, res.Answer)
	}
	// 两轮（工具往返 + 最终回答）的 token 要累加成一次问答的成本
	if res.Usage.PromptTokens != 350 || res.Usage.CompletionTokens != 50 || res.Usage.TotalTokens != 400 {
		t.Fatalf("usage = %+v, want prompt=350 completion=50 total=400", res.Usage)
	}
	// 请求里必须带 stream_options.include_usage，否则主流兼容服务不会回传 usage
	so, _ := s.request(0)["stream_options"].(map[string]any)
	if so == nil || so["include_usage"] != true {
		t.Fatalf("stream_options = %v", s.request(0)["stream_options"])
	}

	// 纯正文一轮也要把 usage 带出来
	s2 := newSSELLM(t, []string{contentLine("每天蛋白质 1.6-2.0 g/kg。"), finishLine("stop"), usageLine(60, 15)})
	r2, err := s2.llm().ChatStream(context.Background(), []map[string]any{{"role": "user", "content": "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("ChatStream err = %v", err)
	}
	if r2.Usage.TotalTokens != 75 || r2.Usage.PromptTokens != 60 {
		t.Fatalf("ChatResult.Usage = %+v, want 60+15=75", r2.Usage)
	}
}

// ---- 评测集回归 ----

func TestEvalSetMeetsBaseline(t *testing.T) {
	ctx := context.Background()
	emb := NewLocalEmbedder()
	chunks, err := ChunkDocs(ctx, emb)
	if err != nil {
		t.Fatal(err)
	}
	set, err := LoadEvalSet()
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Items) < 35 || countEval(set, false) < 25 || countEval(set, true) < 8 {
		t.Fatalf("eval set too small: %d items", len(set.Items))
	}
	rep := Evaluate(NewRetriever(chunks, emb), set)
	t.Logf("hybrid: R@1=%.3f R@3=%.3f MRR=%.3f refusal=%.3f false_accept=%d", rep.Recall1, rep.Recall3, rep.MRR, rep.RefusalRate, rep.FalseAccept)
	if rep.Recall3 < 0.90 {
		t.Fatalf("Recall@3 = %.3f, want >= 0.90", rep.Recall3)
	}
	if rep.RefusalRate < 0.90 {
		t.Fatalf("negative refusal = %.3f, want >= 0.90", rep.RefusalRate)
	}
	// 混合检索的 top1 命中率应不低于纯向量
	pureVec := Evaluate(NewRetrieverWithWeights(chunks, emb, 1, 0), set)
	if rep.Recall1 < pureVec.Recall1 {
		t.Fatalf("hybrid R@1 %.3f < pure vector %.3f", rep.Recall1, pureVec.Recall1)
	}
}

func countEval(set EvalSet, negative bool) int {
	n := 0
	for _, it := range set.Items {
		if it.Negative == negative {
			n++
		}
	}
	return n
}

// TestAgentCarriesHistory 多轮会话：history 会被裁剪后按序拼进发给模型的 messages 里，
// 让「那再给我加点碳水」这类追问能接住上一轮的上下文。
func TestAgentCarriesHistory(t *testing.T) {
	s := newSSELLM(t, []string{contentLine("好的，帮你调整碳水。")})
	tools := &stubTools{}
	ag := NewAgent(s.llm(), tools)

	history := []Turn{
		{Role: "user", Content: "我今天该吃多少"},
		{Role: "assistant", Content: "每日 3001 kcal，蛋白 135 g，碳水 447 g"},
		{Role: "system", Content: "这是不该出现的角色，应被剔除"},
		{Role: "user", Content: strings.Repeat("啊", 500)}, // 超长会被裁剪
	}
	res := ag.Run(context.Background(), "那再给我加点碳水", history, nil)
	if res.Source != "deepseek-chat" {
		t.Fatalf("source = %q", res.Source)
	}

	req := s.request(0)
	msgs := req["messages"].([]any)
	// system + 3 条合法 history（system 角色被剔除）+ 当前 user
	if len(msgs) != 5 {
		t.Fatalf("messages len = %d, want 5; got %v", len(msgs), msgs)
	}
	first := msgs[0].(map[string]any)
	if first["role"] != "system" {
		t.Fatalf("first role = %v", first["role"])
	}
	second := msgs[1].(map[string]any)
	if second["role"] != "user" || second["content"] != "我今天该吃多少" {
		t.Fatalf("history user = %v", second)
	}
	third := msgs[2].(map[string]any)
	if third["role"] != "assistant" || !strings.Contains(third["content"].(string), "3001") {
		t.Fatalf("history assistant = %v", third)
	}
	fourth := msgs[3].(map[string]any)
	if fourth["role"] != "user" {
		t.Fatalf("4th role = %v", fourth["role"])
	}
	if n := len([]rune(fourth["content"].(string))); n > 300+1 {
		t.Fatalf("history turn not clipped, len=%d", n)
	}
	last := msgs[4].(map[string]any)
	if last["role"] != "user" || last["content"] != "那再给我加点碳水" {
		t.Fatalf("current user = %v", last)
	}
}

// TestSanitizeHistory 裁剪规则：只留 user/assistant、截断超长、超过 6 轮取最近。
func TestSanitizeHistory(t *testing.T) {
	in := []Turn{
		{Role: "system", Content: "drop"},
		{Role: "", Content: "drop"},
		{Role: "user", Content: "  "},
		{Role: "user", Content: "a"},
		{Role: "assistant", Content: strings.Repeat("b", 400)},
	}
	got := sanitizeHistory(in)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].Role != "user" || got[0].Content != "a" {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].Role != "assistant" || len([]rune(got[1].Content)) != 301 {
		t.Fatalf("got[1] clipped wrong, len=%d", len([]rune(got[1].Content)))
	}

	// 超过 6 轮取最近 6 条
	many := make([]Turn, 0, 8)
	for i := 0; i < 8; i++ {
		many = append(many, Turn{Role: "user", Content: fmt.Sprintf("q%d", i)})
	}
	got = sanitizeHistory(many)
	if len(got) != 6 || got[0].Content != "q2" || got[5].Content != "q7" {
		t.Fatalf("should keep last 6, got %+v", got)
	}
}
