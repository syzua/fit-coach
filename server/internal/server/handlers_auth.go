package server

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"fitcoach/internal/model"
)

type authReq struct {
	Nickname string `json:"nickname"`
	Password string `json:"password"`
}

func (a *App) register(c *gin.Context) {
	var req authReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}
	nick := strings.TrimSpace(req.Nickname)
	if n := utf8.RuneCountInString(nick); n < 1 || n > 16 {
		fail(c, http.StatusBadRequest, "昵称长度 1-16 个字")
		return
	}
	if l := len(req.Password); l < 6 || l > 32 {
		fail(c, http.StatusBadRequest, "密码长度 6-32 位")
		return
	}
	var cnt int64
	a.db.Model(&model.User{}).Where("nickname = ?", nick).Count(&cnt)
	if cnt > 0 {
		fail(c, http.StatusConflict, "这个昵称已经被用了，换一个吧")
		return
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		fail(c, http.StatusInternalServerError, "注册失败")
		return
	}
	u := model.User{Nickname: nick, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		fail(c, http.StatusInternalServerError, "注册失败")
		return
	}
	token, err := a.issueToken(u.ID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "签发登录态失败")
		return
	}
	ok(c, gin.H{"token": token, "user": u})
}

func (a *App) login(c *gin.Context) {
	var req authReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}
	nick := strings.TrimSpace(req.Nickname)
	var u model.User
	err := a.db.Where("nickname = ?", nick).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !checkPassword(u.PasswordHash, req.Password)) {
		fail(c, http.StatusUnauthorized, "昵称或密码不对")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "登录失败")
		return
	}
	token, err := a.issueToken(u.ID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "签发登录态失败")
		return
	}
	ok(c, gin.H{"token": token, "user": u})
}
