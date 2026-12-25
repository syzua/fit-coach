package server

import (
	"encoding/json"
	"sort"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/coach"
	"fitcoach/internal/model"
)

type trackedView struct {
	ExerciseID   uint    `json:"exercise_id"`
	Exercise     string  `json:"exercise"`
	Muscle       string  `json:"muscle"`
	LastDate     string  `json:"last_date"`
	LastWeightKg float64 `json:"last_weight_kg"`
	LastReps     int     `json:"last_reps"`
	LastSets     int     `json:"last_sets"`
	Sessions     int     `json:"sessions"`
}

func (a *App) dashboard(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	td := a.todayTime()
	today := a.today()
	ws, we := a.weekRange(td)

	var weekLogs []model.TrainingLog
	a.db.Where("user_id = ? AND date >= ? AND date <= ?", u.ID, ws, we).Find(&weekLogs)
	days := map[string]bool{}
	weekSets := 0
	weekVol := 0.0
	for _, l := range weekLogs {
		days[l.Date] = true
		weekSets += l.Sets
		weekVol += l.WeightKg * float64(l.Reps) * float64(l.Sets)
	}
	streak, _ := a.streak.Get(c.Request.Context(), u.ID, today)

	var total int64
	a.db.Model(&model.TrainingLog{}).Where("user_id = ?", u.ID).Count(&total)

	em := a.exerciseMap()
	var recentRows []model.TrainingLog
	a.db.Where("user_id = ?", u.ID).Order("date desc, created_at desc, id desc").Limit(5).Find(&recentRows)
	recent := make([]logView, 0, len(recentRows))
	for _, r := range recentRows {
		recent = append(recent, toLogView(r, em))
	}

	var all []model.TrainingLog
	a.db.Where("user_id = ?", u.ID).Order("date asc, created_at asc, id asc").Find(&all)
	type acc struct {
		ex    model.Exercise
		dates map[string]bool
		last  model.TrainingLog
	}
	accs := map[uint]*acc{}
	for _, l := range all {
		x := accs[l.ExerciseID]
		if x == nil {
			x = &acc{ex: em[l.ExerciseID], dates: map[string]bool{}}
			accs[l.ExerciseID] = x
		}
		x.dates[l.Date] = true
		x.last = l
	}
	tracked := make([]trackedView, 0, len(accs))
	for _, x := range accs {
		tracked = append(tracked, trackedView{
			ExerciseID: x.ex.ID, Exercise: x.ex.Name, Muscle: x.ex.Muscle,
			LastDate: x.last.Date, LastWeightKg: x.last.WeightKg, LastReps: x.last.Reps, LastSets: x.last.Sets,
			Sessions: len(x.dates),
		})
	}
	sort.Slice(tracked, func(i, j int) bool {
		if tracked[i].LastDate != tracked[j].LastDate {
			return tracked[i].LastDate > tracked[j].LastDate
		}
		return tracked[i].ExerciseID < tracked[j].ExerciseID
	})

	p := a.loadProfile(u.ID)
	resp := gin.H{
		"user":             gin.H{"id": u.ID, "nickname": u.Nickname},
		"today":            today,
		"profile_complete": p != nil,
		"profile":          p,
		"nutrition":        nil,
		"stats": gin.H{
			"week_start": ws, "week_end": we,
			"week_workouts": len(days), "week_sets": weekSets, "week_volume_kg": round1(weekVol),
			"streak": streak, "total_logs": total,
		},
		"recent_logs":       recent,
		"exercises_tracked": tracked,
		"latest_advice":     nil,
	}
	if p != nil {
		resp["nutrition"] = coach.CalcNutrition(*p)
	}
	var ad model.Advice
	if err := a.db.Where("user_id = ?", u.ID).Order("id desc").First(&ad).Error; err == nil {
		if json.Valid([]byte(ad.Payload)) {
			resp["latest_advice"] = json.RawMessage(ad.Payload)
		}
	}
	ok(c, resp)
}
