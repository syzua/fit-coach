package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/coach"
	"fitcoach/internal/model"
)

const maxAgentMessageRunes = 300

// readAgentRequest 读取消息、可选的历史对话（多轮会话）与可选的会话 id（跨刷新持久化）。
// history 形如 [{role:"user",content:"..."},{role:"assistant",content:"..."}]，旧在前；最多 8 轮，每轮 300 字。
func readAgentRequest(c *gin.Context) (string, []coach.Turn, any, bool) {
	var req struct {
		Message   string       `json:"message"`
		History   []coach.Turn `json:"history"`
		SessionID any          `json:"session_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return "", nil, nil, false
	}
	msg := strings.TrimSpace(req.Message)
	if n := utf8.RuneCountInString(msg); n < 2 || n > maxAgentMessageRunes {
		fail(c, http.StatusBadRequest, fmt.Sprintf("问题长度 2-%d 个字", maxAgentMessageRunes))
		return "", nil, nil, false
	}
	if len(req.History) > 8 {
		fail(c, http.StatusBadRequest, "历史对话最多 8 轮")
		return "", nil, nil, false
	}
	return msg, req.History, req.SessionID, true
}

// agentPlan 非流式入口：一次返回完整结果（步骤、引用、答案），方便调试与自动化测试。
func (a *App) agentPlan(c *gin.Context) {
	u, okv := a.currentUser(c)
	if !okv {
		return
	}
	msg, history, sessionID, okv := readAgentRequest(c)
	if !okv {
		return
	}
	sess, _, okv := a.resolveSession(c, u.ID, sessionID)
	if !okv {
		return
	}
	ag := coach.NewAgent(a.llm, a.newTools(u.ID))
	start := time.Now()
	res := ag.Run(c.Request.Context(), msg, history, nil)
	elapsed := time.Since(start)
	a.saveAgentRun(u.ID, msg, res, elapsed)
	// 会话持久化：无论新会话还是续接都写，返回的 sid 回给前端（下次追问 / 刷新后恢复用）
	var sid *uint
	if sess != nil {
		sid = &sess.ID
	}
	persisted := a.persistSessionMessage(u.ID, sid, msg, res)
	resp := gin.H{
		"answer":     res.Answer,
		"steps":      res.Steps,
		"citations":  res.Citations,
		"source":     res.Source,
		"rounds":     res.Rounds,
		"usage":      res.Usage,
		"latency_ms": elapsed.Milliseconds(),
	}
	if persisted != 0 {
		resp["session_id"] = persisted
	}
	ok(c, resp)
}

// agentStream 流式入口（SSE）：
//
//	event: step  -> 一次工具调用（tool / args / summary / ms）
//	event: delta -> 正文增量 {"text": "..."}
//	event: done  -> 完整结果（answer / steps / citations / source / rounds / latency_ms）
//	event: error -> 运行期异常
func (a *App) agentStream(c *gin.Context) {
	u, okv := a.currentUser(c)
	if !okv {
		return
	}
	msg, history, sessionID, okv := readAgentRequest(c)
	if !okv {
		return
	}
	sess, _, okv := a.resolveSession(c, u.ID, sessionID)
	if !okv {
		return
	}

	w := c.Writer
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	// 让 Nginx 不要缓冲这条响应，否则流式会变成“憋完一次性返回”
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	send := func(event string, payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	// 先推一个注释帧，把响应头尽快送到浏览器和反向代理
	_, _ = fmt.Fprint(w, ": connected\n\n")
	if flusher != nil {
		flusher.Flush()
	}

	start := time.Now()
	ag := coach.NewAgent(a.llm, a.newTools(u.ID))
	res := ag.Run(c.Request.Context(), msg, history, func(ev coach.Event) {
		switch ev.Type {
		case "delta":
			send("delta", gin.H{"text": ev.Text})
		case "step":
			if ev.Step != nil {
				send("step", ev.Step)
			}
		}
	})
	elapsed := time.Since(start)
	a.saveAgentRun(u.ID, msg, res, elapsed)
	var sid *uint
	if sess != nil {
		sid = &sess.ID
	}
	persisted := a.persistSessionMessage(u.ID, sid, msg, res)
	done := gin.H{
		"answer":     res.Answer,
		"steps":      res.Steps,
		"citations":  res.Citations,
		"source":     res.Source,
		"rounds":     res.Rounds,
		"usage":      res.Usage,
		"latency_ms": elapsed.Milliseconds(),
	}
	if persisted != 0 {
		done["session_id"] = persisted
	}
	send("done", done)
}

// saveAgentRun 把这次对话落库（失败不影响响应）。
func (a *App) saveAgentRun(uid uint, msg string, res coach.AgentResult, elapsed time.Duration) {
	steps := res.Steps
	if steps == nil {
		steps = []coach.Step{}
	}
	cits := res.Citations
	if cits == nil {
		cits = []coach.Hit{}
	}
	stepsJSON, _ := json.Marshal(steps)
	citsJSON, _ := json.Marshal(cits)
	_ = a.db.Create(&model.AgentRun{
		UserID:    uid,
		Message:   clip(msg, 300),
		Answer:    res.Answer,
		Steps:     string(stepsJSON),
		Citations: string(citsJSON),
		Source:    res.Source,
		Rounds:    res.Rounds,
		LatencyMS: elapsed.Milliseconds(),
		Tokens:    res.Usage.TotalTokens,
	}).Error
}
