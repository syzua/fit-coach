package coach

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Toolbox 智能体能用的工具集合。由 server 层按请求构造（带当前用户与数据库访问）。
type Toolbox interface {
	Specs() []ToolSpec
	// Call 执行一个工具：Content 回传给模型，Summary 给人看（步骤卡片 / 本地兜底文案），
	// Error 非空表示这次调用失败（例如还没填档案、动作不存在）。
	Call(ctx context.Context, name string, args map[string]any) ToolOutcome
}

// ToolOutcome 一次工具调用的结果。
type ToolOutcome struct {
	Content   string
	Summary   string
	Citations []Hit
	Error     string
}

// Step 一次工具调用的留痕，前端用它画步骤卡片。
type Step struct {
	Index   int            `json:"index"`
	Tool    string         `json:"tool"`
	Args    map[string]any `json:"args"`
	Summary string         `json:"summary"`
	MS      int64          `json:"ms"`
	Error   string         `json:"error,omitempty"`
}

// Event 流式事件：delta = 正文增量，step = 完成一次工具调用。
type Event struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	Step *Step  `json:"step,omitempty"`
}

// AgentResult 一次智能体运行的完整结果。
type AgentResult struct {
	Answer    string `json:"answer"`
	Steps     []Step `json:"steps"`
	Citations []Hit  `json:"citations"`
	Source    string `json:"source"` // 模型名 | local | local-fallback
	Rounds    int    `json:"rounds"`
	Usage     Usage  `json:"usage"` // 多轮工具往返的 token 合计；本地模式为 0
}

// Agent 是一个最小的 Function Calling 循环：模型决定调哪个工具 → 程序执行 → 结果回填 → 再问模型，
// 直到模型给出最终回答或达到轮数上限。没配 key 时退化成确定性的本地工具编排。
type Agent struct {
	llm      *LLM
	tools    Toolbox
	maxSteps int
}

func NewAgent(llm *LLM, tools Toolbox) *Agent {
	return &Agent{llm: llm, tools: tools, maxSteps: 4}
}

const agentSystemPrompt = `你是一个能够调用工具的健身 AI 教练智能体。必须遵守：
1. 凡涉及用户的训练记录、下次重量、每日热量与营养，必须先调用工具获取，不能凭空编造；下次重量、组数、次数、热量、营养素等数字必须原样引用工具结果，禁止重算或修改。
2. 涉及训练方法、饮食原则等通用知识时，调用 search_knowledge_base 检索，只依据检索到的片段回答；引用时在句末标注 [编号]，编号必须与工具返回的编号一致。
3. 工具报错或知识库里没有相关内容时，如实说明，不要硬编。
4. 先判断需要哪些工具，互不依赖的尽量在同一轮并行调用。
5. 最终回答用中文，200 字以内，分点清楚，不要使用 Markdown 标题。`

const (
	noAnswerText  = "知识库里没有找到和这个问题相关的内容。可以换个方向问，比如某个动作的下次重量、每天该吃多少，或者训练和饮食的知识。"
	noProfileText = "你还没有在「我的」里填写身体档案，教练算不出热量和饮食建议。"
	toolFailText  = "刚才的工具调用没有成功，换个说法再问我一次吧。"
)

// noAnswerText 也给 HTTP 层复用（/api/ai/ask 无命中时同口径）。
func NoAnswerText() string { return noAnswerText }

// Turn 一轮历史对话：role 为 user | assistant，content 是文本。
// 多轮会话时由调用方把之前的问答传进来，让智能体能接住「那再给我加点碳水」这类追问。
type Turn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Run 执行一次对话。history 是之前的对话（旧在前），可传 nil；emit 可以为 nil，所有事件都通过它实时推出（SSE 场景）。
func (a *Agent) Run(ctx context.Context, userMsg string, history []Turn, emit func(Event)) AgentResult {
	if emit == nil {
		emit = func(Event) {}
	}
	if a.tools == nil {
		return AgentResult{Answer: "教练工具没有装配好，暂时无法回答。", Source: "local"}
	}
	if !a.llm.Enabled() {
		return a.localRun(ctx, userMsg, history, emit, "local")
	}

	res := AgentResult{Source: a.llm.Label(), Steps: []Step{}, Citations: []Hit{}}
	msgs := []map[string]any{
		{"role": "system", "content": agentSystemPrompt},
	}
	for _, t := range sanitizeHistory(history) {
		msgs = append(msgs, map[string]any{"role": t.Role, "content": t.Content})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": userMsg})
	specs := a.tools.Specs()

	for round := 1; round <= a.maxSteps; round++ {
		res.Rounds = round
		out, err := a.llm.ChatStream(ctx, msgs, specs, func(d string) {
			emit(Event{Type: "delta", Text: d})
		})
		if err != nil {
			// 第一次请求就失败：完全退回本地编排；中途失败：用已经拿到的工具结果写一个本地兜底回答
			if len(res.Steps) == 0 {
				return a.localRun(ctx, userMsg, history, emit, "local-fallback")
			}
			res.Answer = composeLocalAnswer(res.Steps, res.Citations, userMsg)
			if res.Answer == "" {
				res.Answer = toolFailText
			}
			res.Source = "local-fallback"
			return res
		}
		// 每轮（含工具往返）的 token 都累加起来，作为这次问答的真实成本
		res.Usage.Add(out.Usage)

		msgs = append(msgs, assistantMessage(out))
		if len(out.ToolCalls) == 0 {
			res.Answer = out.Content
			return res
		}

		for _, tc := range out.ToolCalls {
			st, outcome := a.callTool(ctx, tc, len(res.Steps), emit)
			res.Steps = append(res.Steps, st)
			if len(outcome.Citations) > 0 {
				res.Citations = append(res.Citations, outcome.Citations...)
			}
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": outcome.Content})
		}
	}

	// 轮数用完还没给最终回答：用已有的工具结果兜底，避免让用户看到空回复
	res.Answer = composeLocalAnswer(res.Steps, res.Citations, userMsg)
	if res.Answer == "" {
		res.Answer = noAnswerText
	}
	res.Source = "local-fallback"
	return res
}

func assistantMessage(r ChatResult) map[string]any {
	m := map[string]any{"role": "assistant", "content": r.Content}
	if len(r.ToolCalls) > 0 {
		tcs := make([]map[string]any, 0, len(r.ToolCalls))
		for _, tc := range r.ToolCalls {
			tcs = append(tcs, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Args,
				},
			})
		}
		m["tool_calls"] = tcs
	}
	return m
}

func (a *Agent) callTool(ctx context.Context, tc ToolCall, idx int, emit func(Event)) (Step, ToolOutcome) {
	args := map[string]any{}
	if raw := strings.TrimSpace(tc.Args); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			out := ToolOutcome{
				Content: `{"error":"工具参数不是合法的 JSON 对象，请按工具的参数定义重新调用"}`,
				Summary: "参数格式不对，已跳过",
				Error:   "bad arguments",
			}
			st := Step{Index: idx, Tool: tc.Name, Args: args, Summary: out.Summary, Error: out.Error}
			emit(Event{Type: "step", Step: &st})
			return st, out
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	start := time.Now()
	out := a.tools.Call(ctx, tc.Name, args)
	st := Step{
		Index:   idx,
		Tool:    tc.Name,
		Args:    args,
		Summary: out.Summary,
		MS:      time.Since(start).Milliseconds(),
		Error:   out.Error,
	}
	if st.Summary == "" {
		st.Summary = clipRunes(out.Content, 60)
	}
	emit(Event{Type: "step", Step: &st})
	return st, out
}

// localRun 没配 key（或模型调用失败）时的确定性编排：按关键词决定调哪些工具，
// 再按固定模板把工具结果拼成回答。工具、步骤留痕、引用与有模型时完全一致。
func (a *Agent) localRun(ctx context.Context, userMsg string, history []Turn, emit func(Event), source string) AgentResult {
	res := AgentResult{Source: source, Steps: []Step{}, Citations: []Hit{}}
	type call struct {
		name string
		args map[string]any
	}
	var plan []call
	// 多轮追问：把历史里最近一轮的上下文并入当前消息，让「那再给我加点碳水」能接上上一轮的答案
	effectiveMsg := userMsg
	if len(history) > 0 {
		var sb strings.Builder
		sb.WriteString("前文对话：\n")
		for _, t := range sanitizeHistory(history) {
			role := "用户"
			if t.Role == "assistant" {
				role = "教练"
			}
			sb.WriteString(role + "：" + clipRunes(t.Content, 120) + "\n")
		}
		sb.WriteString("当前问题：" + userMsg)
		effectiveMsg = sb.String()
	}
	if wantsLoad(effectiveMsg) {
		plan = append(plan, call{"recommend_next_load", map[string]any{"exercise": effectiveMsg}})
	}
	if wantsFood(effectiveMsg) {
		plan = append(plan, call{"calc_nutrition", map[string]any{}})
	}
	plan = append(plan, call{"search_knowledge_base", map[string]any{"query": purifyQuery(effectiveMsg), "top_k": 3}})

	for i, p := range plan {
		start := time.Now()
		out := a.tools.Call(ctx, p.name, p.args)
		st := Step{Index: i, Tool: p.name, Args: p.args, Summary: out.Summary, MS: time.Since(start).Milliseconds(), Error: out.Error}
		if st.Summary == "" {
			st.Summary = clipRunes(out.Content, 60)
		}
		res.Steps = append(res.Steps, st)
		if len(out.Citations) > 0 {
			res.Citations = append(res.Citations, out.Citations...)
		}
		cp := st
		emit(Event{Type: "step", Step: &cp})
	}
	res.Rounds = 1
	res.Answer = composeLocalAnswer(res.Steps, res.Citations, userMsg)
	if res.Answer == "" {
		res.Answer = noAnswerText
	}
	streamText(res.Answer, emit)
	return res
}

// composeLocalAnswer 用工具步骤拼回答；LLM 中途失败或轮数用尽时也用它兜底。
func composeLocalAnswer(steps []Step, citations []Hit, userMsg string) string {
	var plan, eat []string
	for _, s := range steps {
		if s.Error != "" {
			continue
		}
		switch s.Tool {
		case "recommend_next_load":
			plan = append(plan, s.Summary)
		case "calc_nutrition":
			eat = append(eat, s.Summary)
		}
	}
	var b strings.Builder
	if len(plan) > 0 {
		b.WriteString("下次怎么练：" + strings.Join(plan, "；") + "\n")
	}
	if len(eat) > 0 {
		b.WriteString("今天怎么吃：" + strings.Join(eat, "；") + "\n")
	}
	if b.Len() == 0 {
		if len(citations) > 0 {
			return localAnswerFromHits(citations)
		}
		// 只有「算热量 / 推荐重量」失败（比如没填档案）时，把失败原因说清楚
		for _, s := range steps {
			if s.Error != "" && (s.Tool == "calc_nutrition" || s.Tool == "recommend_next_load") {
				if s.Tool == "calc_nutrition" {
					return noProfileText
				}
				return s.Summary
			}
		}
		return ""
	}
	answer := strings.TrimSpace(b.String())
	if len(citations) > 0 {
		answer += fmt.Sprintf("\n依据《%s · %s》：%s", citations[0].Doc, citations[0].Heading, clipRunes(citations[0].Content, 64))
	}
	return answer
}

// localAnswerFromHits 纯知识库问题的本地回答：取前两条命中的原文摘要。
func localAnswerFromHits(cits []Hit) string {
	var b strings.Builder
	b.WriteString("根据知识库：")
	for i, h := range cits {
		if i >= 2 {
			break
		}
		fmt.Fprintf(&b, "\n%d. 《%s · %s》%s", i+1, h.Doc, h.Heading, clipRunes(h.Content, 110))
	}
	return b.String()
}

func streamText(text string, emit func(Event)) {
	r := []rune(text)
	const chunk = 6
	for i := 0; i < len(r); i += chunk {
		end := i + chunk
		if end > len(r) {
			end = len(r)
		}
		emit(Event{Type: "delta", Text: string(r[i:end])})
	}
}

// purifyQuery 把口语化的整句压成检索词：去掉数字/单位（60kg、8 次）、第一人称和疑问词，
// 只留实词。本地兜底没有模型帮忙改写 query，不去噪的话「我深蹲 60kg 做了 8 次，下次该练多少」
// 这种长句会被数字和虚词稀释，关键词覆盖率掉到门控以下，知识库明明有相关内容却检索不到。
func purifyQuery(msg string) string {
	var b strings.Builder
	for _, r := range msg {
		if unicode.Is(unicode.Han, r) {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	s := b.String()
	s = kbQueryStripper.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

var kbQueryStripper = strings.NewReplacer(
	"帮我", " ", "我想", " ", "我要", " ", "我的", " ", "我", " ",
	"做了", " ", "练了", " ", "下次该", " ", "今天", " ", "请问", " ",
	"多少", " ", "怎么", " ", "怎样", " ", "如何", " ", "什么", " ", "吗", " ",
)

func wantsLoad(q string) bool {
	return containsAny(q, []string{
		"下次", "加重", "加多少", "该练", "练多少", "多重", "重量", "kg", "公斤", "减载", "平台", "进步",
		"深蹲", "卧推", "硬拉", "推举", "划船", "弯举", "下拉", "分腿蹲", "腿举", "提踵", "引体", "臂屈伸", "面拉", "举腿", "平板支撑",
	})
}

// wantsFood 判断要不要替用户算每日营养：只提「减脂期蛋白质吃多少」「肌酸怎么吃」这类
// 通用知识问题不算（交给知识库检索）；带「我 / 今天 / 帮我」等个人语境才算。
func wantsFood(q string) bool {
	if !containsAny(q, []string{"吃", "热量", "卡路里", "kcal", "大卡", "蛋白", "碳水", "脂肪", "饮食", "营养", "减脂", "增肌", "补剂", "肌酸"}) {
		return false
	}
	if containsAny(q, []string{"我", "帮我", "今天"}) {
		return true
	}
	return !containsAny(q, []string{
		"每公斤", "减脂期", "增肌期", "训练前", "训练后", "多少合适", "是什么", "什么是", "为什么",
		"怎么选", "要不要", "需要吗", "怎么吃", "吃多少", "吃什么", "多久", "几组", "几次", "几小时", "还是", "吗",
	})
}

func containsAny(s string, subs []string) bool {
	ls := strings.ToLower(s)
	for _, sub := range subs {
		if strings.Contains(ls, strings.ToLower(sub)) {
			return true
		}
	}
	return false
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// sanitizeHistory 把调用方传来的历史裁剪成安全、可控的对话：只保留 user/assistant 两种角色、
// 每轮不超过 maxHistoryTurnRunes 字、最多 maxHistoryTurns 轮（新近的优先）。
func sanitizeHistory(history []Turn) []Turn {
	const maxHistoryTurns = 6
	const maxHistoryTurnRunes = 300
	if len(history) == 0 {
		return nil
	}
	out := make([]Turn, 0, len(history))
	for _, t := range history {
		role := strings.ToLower(strings.TrimSpace(t.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		content := strings.TrimSpace(t.Content)
		if content == "" {
			continue
		}
		out = append(out, Turn{Role: role, Content: clipRunes(content, maxHistoryTurnRunes)})
	}
	if len(out) > maxHistoryTurns {
		out = out[len(out)-maxHistoryTurns:]
	}
	return out
}
