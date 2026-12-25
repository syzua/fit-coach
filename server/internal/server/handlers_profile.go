package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"fitcoach/internal/coach"
	"fitcoach/internal/model"
)

type profileReq struct {
	Sex           string  `json:"sex"`
	Age           int     `json:"age"`
	HeightCm      float64 `json:"height_cm"`
	WeightKg      float64 `json:"weight_kg"`
	Goal          string  `json:"goal"`
	ActivityLevel string  `json:"activity_level"`
}

var (
	validSex      = map[string]bool{"male": true, "female": true}
	validGoal     = map[string]bool{"cut": true, "maintain": true, "bulk": true}
	validActivity = map[string]bool{"sedentary": true, "light": true, "moderate": true, "high": true}
)

func (a *App) loadProfile(uid uint) *model.Profile {
	var p model.Profile
	if err := a.db.First(&p, "user_id = ?", uid).Error; err != nil {
		return nil
	}
	return &p
}

func (a *App) getProfile(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	p := a.loadProfile(u.ID)
	if p == nil {
		ok(c, gin.H{"profile": nil, "nutrition": nil})
		return
	}
	ok(c, gin.H{"profile": p, "nutrition": coach.CalcNutrition(*p)})
}

func (a *App) putProfile(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	var req profileReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}
	switch {
	case !validSex[req.Sex]:
		fail(c, http.StatusBadRequest, "性别只能是 male / female")
		return
	case req.Age < 12 || req.Age > 100:
		fail(c, http.StatusBadRequest, "年龄填写 12-100 之间的整数")
		return
	case req.HeightCm < 100 || req.HeightCm > 250:
		fail(c, http.StatusBadRequest, "身高填写 100-250 cm")
		return
	case req.WeightKg < 25 || req.WeightKg > 300:
		fail(c, http.StatusBadRequest, "体重填写 25-300 kg")
		return
	case !validGoal[req.Goal]:
		fail(c, http.StatusBadRequest, "目标只能是 cut（减脂）/ maintain（维持）/ bulk（增肌）")
		return
	case !validActivity[req.ActivityLevel]:
		fail(c, http.StatusBadRequest, "活动量只能是 sedentary / light / moderate / high")
		return
	}
	p := model.Profile{
		UserID: u.ID, Sex: req.Sex, Age: req.Age, HeightCm: req.HeightCm, WeightKg: req.WeightKg,
		Goal: req.Goal, ActivityLevel: req.ActivityLevel, UpdatedAt: time.Now(),
	}
	err := a.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"sex", "age", "height_cm", "weight_kg", "goal", "activity_level", "updated_at"}),
	}).Create(&p).Error
	if err != nil {
		fail(c, http.StatusInternalServerError, "保存失败，请重试")
		return
	}
	ok(c, gin.H{"profile": p, "nutrition": coach.CalcNutrition(p)})
}

func isNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }
