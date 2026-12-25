package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/coach"
	"fitcoach/internal/model"
)

// listSessions 列出当前用户的会话（按最近更新倒序），只带摘要，不带消息。
func (a *App) listSessions(c *gin.Context) {
	u, okv := a.currentUser(c)
	if !okv {
		return
	}
	var sessions []model.Session
	if err := a.db.Where("user_id = ?", u.ID).Order("updated_at DESC").Limit(50).Find(&sessions).Error; err != nil {
		fail(c, http.StatusInternalServerError, "读取会话失败")
		return
	}
	if sessions == nil {
		sessions = []model.Session{}
	}
	ok(c, gin.H{"sessions": sessions})
}

// getSession 返回单个会话及其全部消息（消息里的 steps / citations 反序列化成对象）。
func (a *App) getSession(c *gin.Context) {
	u, okv := a.currentUser(c)
	if !okv {
		return
	}
	id, err := atoi(c.Param("id"))
	if err != nil {
		fail(c, http.StatusBadRequest, "会话 id 不对")
		return
	}
	var sess model.Session
	if err := a.db.Where("id = ? AND user_id = ?", id, u.ID).First(&sess).Error; err != nil {
		fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	var msgs []model.SessionMessage
	if err := a.db.Where("session_id = ?", id).Order("id ASC").Find(&msgs).Error; err != nil {
		fail(c, http.StatusInternalServerError, "读取消息失败")
		return
	}
	type msgOut struct {
		ID        uint            `json:"id"`
		Role      string          `json:"role"`
		Content   string          `json:"content"`
		Steps     []coach.Step    `json:"steps,omitempty"`
		Citations []coach.Hit     `json:"citations,omitempty"`
	}
	out := make([]msgOut, 0, len(msgs))
	for _, m := range msgs {
		mo := msgOut{ID: m.ID, Role: m.Role, Content: m.Content}
		if m.Steps != "" {
			_ = json.Unmarshal([]byte(m.Steps), &mo.Steps)
		}
		if m.Citations != "" {
			_ = json.Unmarshal([]byte(m.Citations), &mo.Citations)
		}
		out = append(out, mo)
	}
	ok(c, gin.H{"session": sess, "messages": out})
}

// deleteSession 删除会话及其消息（只能删自己的）。
func (a *App) deleteSession(c *gin.Context) {
	u, okv := a.currentUser(c)
	if !okv {
		return
	}
	id, err := atoi(c.Param("id"))
	if err != nil {
		fail(c, http.StatusBadRequest, "会话 id 不对")
		return
	}
	res := a.db.Where("id = ? AND user_id = ?", id, u.ID).Delete(&model.Session{})
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "删除失败")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	_ = a.db.Where("session_id = ?", id).Delete(&model.SessionMessage{})
	ok(c, gin.H{"deleted": true})
}

// resolveSession 解析请求里的 session_id（可选）：合法则归属校验后返回，非法/越权返回错误。
// 返回 (session, found, ok)。session 为空表示「新会话」。
func (a *App) resolveSession(c *gin.Context, uid uint, raw any) (*model.Session, bool, bool) {
	if raw == nil {
		return nil, false, true
	}
	id, err := toUint(raw)
	if err != nil {
		fail(c, http.StatusBadRequest, "会话 id 不对")
		return nil, false, false
	}
	var sess model.Session
	if err := a.db.Where("id = ? AND user_id = ?", id, uid).First(&sess).Error; err != nil {
		fail(c, http.StatusNotFound, "会话不存在")
		return nil, false, false
	}
	return &sess, true, true
}

// persistSessionMessage 把一轮问答写进会话（sessionID 为 nil 则新建会话），返回会话 id。
// 失败不影响主流程（教练回答照常返回），返回 0 表示落库失败。
func (a *App) persistSessionMessage(uid uint, sessionID *uint, msg string, res coach.AgentResult) uint {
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

	if sessionID == nil {
		sess := model.Session{UserID: uid, Title: clip(msg, 32)}
		if err := a.db.Create(&sess).Error; err != nil {
			return 0
		}
		sessionID = &sess.ID
	} else {
		_ = a.db.Model(&model.Session{}).Where("id = ?", *sessionID).Update("updated_at", now())
	}

	_ = a.db.Create(&model.SessionMessage{
		SessionID: *sessionID,
		Role:      "user",
		Content:   clip(msg, 300),
	}).Error
	_ = a.db.Create(&model.SessionMessage{
		SessionID: *sessionID,
		Role:      "assistant",
		Content:   res.Answer,
		Steps:     string(stepsJSON),
		Citations: string(citsJSON),
	}).Error
	return *sessionID
}

func toUint(v any) (uint, error) {
	switch n := v.(type) {
	case float64:
		return uint(n), nil
	case int:
		return uint(n), nil
	case int64:
		return uint(n), nil
	case string:
		return atoi(strings.TrimSpace(n))
	default:
		return 0, errBadID
	}
}

var errBadID = errors.New("bad id")
