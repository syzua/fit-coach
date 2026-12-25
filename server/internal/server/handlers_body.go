package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/model"
)

type bodyMetricReq struct {
	Date     string  `json:"date"`
	WeightKg float64 `json:"weight_kg"`
	WaistCm  float64 `json:"waist_cm"`
	ChestCm  float64 `json:"chest_cm"`
	HipCm    float64 `json:"hip_cm"`
}

// recordBodyMetric 记一条身体数据：体重必填，围度可选；同一天重复记会覆盖。
// 记录体重后顺手把身体档案里的体重同步成最新值，保证热量计算用的是最新体重。
func (a *App) recordBodyMetric(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	var req bodyMetricReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}
	date := strings.TrimSpace(req.Date)
	today := a.today()
	if date == "" {
		date = today
	}
	if _, err := time.ParseInLocation("2006-01-02", date, a.cfg.Loc); err != nil || date > today {
		fail(c, http.StatusBadRequest, "日期格式应为 YYYY-MM-DD，且不能是未来")
		return
	}
	if req.WeightKg < 25 || req.WeightKg > 300 {
		fail(c, http.StatusBadRequest, "体重填写 25-300 kg")
		return
	}
	cm := func(v float64, name string) bool {
		if v != 0 && (v < 30 || v > 200) {
			fail(c, http.StatusBadRequest, name+"填写 30-200 cm，不记就填 0")
			return false
		}
		return true
	}
	if !cm(req.WaistCm, "腰围") || !cm(req.ChestCm, "胸围") || !cm(req.HipCm, "臀围") {
		return
	}

	var existing model.BodyMetric
	err := a.db.Where("user_id = ? AND date = ?", u.ID, date).First(&existing).Error
	row := model.BodyMetric{
		UserID:   u.ID,
		Date:     date,
		WeightKg: round1(req.WeightKg),
		WaistCm:  round1(req.WaistCm),
		ChestCm:  round1(req.ChestCm),
		HipCm:    round1(req.HipCm),
	}
	if err == nil {
		row.ID = existing.ID
		row.CreatedAt = existing.CreatedAt
		if e := a.db.Model(&model.BodyMetric{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"weight_kg": row.WeightKg, "waist_cm": row.WaistCm, "chest_cm": row.ChestCm, "hip_cm": row.HipCm,
		}).Error; e != nil {
			fail(c, http.StatusInternalServerError, "保存失败，请重试")
			return
		}
	} else {
		if e := a.db.Create(&row).Error; e != nil {
			fail(c, http.StatusInternalServerError, "保存失败，请重试")
			return
		}
	}

	// 同步档案体重：只有当这条记录是该用户最新的一条身体数据时才回写，
	// 避免补记历史体重把档案里的最新体重覆盖回去。
	var latest model.BodyMetric
	if e := a.db.Where("user_id = ?", u.ID).Order("date desc, id desc").First(&latest).Error; e == nil && latest.ID == row.ID {
		_ = a.db.Model(&model.Profile{}).Where("user_id = ?", u.ID).Update("weight_kg", row.WeightKg)
	}

	ok(c, gin.H{"item": row, "updated": err == nil})
}

// listBodyMetrics 返回身体数据时间序列（日期升序），供前端画曲线。
func (a *App) listBodyMetrics(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	limit := 200
	if n, err := strconv.Atoi(c.Query("limit")); err == nil && n > 0 && n <= 500 {
		limit = n
	}
	var rows []model.BodyMetric
	if err := a.db.Where("user_id = ?", u.ID).Order("date asc, id asc").Limit(limit).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "读取身体数据失败")
		return
	}
	ok(c, gin.H{"items": rows})
}

func (a *App) deleteBodyMetric(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "参数不对")
		return
	}
	res := a.db.Where("id = ? AND user_id = ?", id, u.ID).Delete(&model.BodyMetric{})
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "删除失败，请重试")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "这条记录不存在")
		return
	}
	ok(c, gin.H{"deleted": true})
}
