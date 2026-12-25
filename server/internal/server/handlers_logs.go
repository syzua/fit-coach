package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/model"
)

type logView struct {
	model.TrainingLog
	Exercise string  `json:"exercise"`
	Muscle   string  `json:"muscle"`
	VolumeKg float64 `json:"volume_kg"`
}

func toLogView(l model.TrainingLog, em map[uint]model.Exercise) logView {
	ex := em[l.ExerciseID]
	return logView{
		TrainingLog: l,
		Exercise:    ex.Name,
		Muscle:      ex.Muscle,
		VolumeKg:    round1(l.WeightKg * float64(l.Reps) * float64(l.Sets)),
	}
}

func (a *App) listLogs(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	q := a.db.Model(&model.TrainingLog{}).Where("user_id = ?", u.ID)
	if ex := c.Query("exercise_id"); ex != "" {
		if id, err := strconv.ParseUint(ex, 10, 64); err == nil {
			q = q.Where("exercise_id = ?", id)
		}
	}
	limit := 50
	if n, err := strconv.Atoi(c.Query("limit")); err == nil && n > 0 {
		limit = n
	}
	if limit > 200 {
		limit = 200
	}
	var rows []model.TrainingLog
	if err := q.Order("date desc, created_at desc, id desc").Limit(limit).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "读取训练记录失败")
		return
	}
	em := a.exerciseMap()
	items := make([]logView, 0, len(rows))
	for _, r := range rows {
		items = append(items, toLogView(r, em))
	}
	ok(c, gin.H{"items": items})
}

type logReq struct {
	ExerciseID uint    `json:"exercise_id"`
	Date       string  `json:"date"`
	WeightKg   float64 `json:"weight_kg"`
	Reps       int     `json:"reps"`
	Sets       int     `json:"sets"`
	RPE        float64 `json:"rpe"`
	Note       string  `json:"note"`
}

func (a *App) createLog(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	var req logReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}
	var ex model.Exercise
	if req.ExerciseID == 0 || a.db.First(&ex, req.ExerciseID).Error != nil {
		fail(c, http.StatusBadRequest, "动作不存在，先从动作库里选一个")
		return
	}
	date := strings.TrimSpace(req.Date)
	today := a.today()
	if date == "" {
		date = today
	}
	if _, err := time.ParseInLocation("2006-01-02", date, a.cfg.Loc); err != nil {
		fail(c, http.StatusBadRequest, "日期格式应为 YYYY-MM-DD")
		return
	}
	if date > today {
		fail(c, http.StatusBadRequest, "不能记录未来的训练")
		return
	}
	switch {
	case req.WeightKg < 0 || req.WeightKg > 600:
		fail(c, http.StatusBadRequest, "重量填写 0-600 kg，自重动作可以填 0")
		return
	case req.Reps < 1 || req.Reps > 100:
		fail(c, http.StatusBadRequest, "次数填写 1-100")
		return
	case req.Sets < 1 || req.Sets > 20:
		fail(c, http.StatusBadRequest, "组数填写 1-20")
		return
	case req.RPE != 0 && (req.RPE < 4 || req.RPE > 10):
		fail(c, http.StatusBadRequest, "RPE 在 4-10 之间（不记录就填 0）")
		return
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > 100 {
		fail(c, http.StatusBadRequest, "备注最多 100 个字")
		return
	}
	row := model.TrainingLog{
		UserID: u.ID, ExerciseID: ex.ID, Date: date,
		WeightKg: round1(req.WeightKg), Reps: req.Reps, Sets: req.Sets, RPE: req.RPE, Note: note,
	}
	if err := a.db.Create(&row).Error; err != nil {
		fail(c, http.StatusInternalServerError, "保存失败，请重试")
		return
	}
	streak, _ := a.streak.Mark(c.Request.Context(), u.ID, date)
	ok(c, gin.H{"item": toLogView(row, map[uint]model.Exercise{ex.ID: ex}), "streak": streak})
}

func (a *App) deleteLog(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "参数不对")
		return
	}
	res := a.db.Where("id = ? AND user_id = ?", id, u.ID).Delete(&model.TrainingLog{})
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

type fitDayRecord struct {
	Date     string  `json:"date"`
	Exercise string  `json:"exercise"`
	WeightKg float64 `json:"weight_kg"`
	Reps     int     `json:"reps"`
	Sets     int     `json:"sets"`
	RPE      float64 `json:"rpe"`
	Note     string  `json:"note"`
}

// importFitDay FitDay 导入适配层：接收 FitDay 导出的 JSON 记录，映射动作名后写入同一张训练记录表。
// 等 FitDay 提供正式导出文件或接口后，只需要换掉请求体的解析来源。
func (a *App) importFitDay(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	var req struct {
		Records []fitDayRecord `json:"records"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, `参数格式不对，需要 {"records":[...]}`)
		return
	}
	if len(req.Records) == 0 || len(req.Records) > 500 {
		fail(c, http.StatusBadRequest, "records 数量需在 1-500 条之间")
		return
	}
	byName := map[string]model.Exercise{}
	em := a.exerciseMap()
	for _, x := range em {
		byName[x.Name] = x
	}
	today := a.today()
	var rows []model.TrainingLog
	skipped := 0
	unknown := map[string]bool{}
	dates := map[string]bool{}
	for _, r := range req.Records {
		ex, found := byName[strings.TrimSpace(r.Exercise)]
		if !found {
			unknown[strings.TrimSpace(r.Exercise)] = true
			skipped++
			continue
		}
		date := strings.TrimSpace(r.Date)
		if _, err := time.ParseInLocation("2006-01-02", date, a.cfg.Loc); err != nil || date > today {
			skipped++
			continue
		}
		if r.Reps < 1 || r.Reps > 100 || r.Sets < 1 || r.Sets > 20 || r.WeightKg < 0 || r.WeightKg > 600 || r.RPE < 0 || r.RPE > 10 {
			skipped++
			continue
		}
		note := strings.TrimSpace(r.Note)
		if utf8.RuneCountInString(note) > 100 {
			note = string([]rune(note)[:100])
		}
		rows = append(rows, model.TrainingLog{
			UserID: u.ID, ExerciseID: ex.ID, Date: date,
			WeightKg: round1(r.WeightKg), Reps: r.Reps, Sets: r.Sets, RPE: r.RPE, Note: note,
		})
		dates[date] = true
	}
	imported := 0
	if len(rows) > 0 {
		if err := a.db.CreateInBatches(rows, 100).Error; err != nil {
			fail(c, http.StatusInternalServerError, "导入失败，请重试")
			return
		}
		imported = len(rows)
		for d := range dates {
			_, _ = a.streak.Mark(c.Request.Context(), u.ID, d)
		}
	}
	unk := make([]string, 0, len(unknown))
	for k := range unknown {
		unk = append(unk, k)
	}
	sort.Strings(unk)
	if len(unk) > 10 {
		unk = unk[:10]
	}
	ok(c, gin.H{"imported": imported, "skipped": skipped, "unknown_exercises": unk})
}
