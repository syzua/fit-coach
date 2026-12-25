package server

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/model"
)

func (a *App) listExercises(c *gin.Context) {
	var rows []model.Exercise
	q := a.db.Order("id asc")
	if m := c.Query("muscle"); m != "" {
		q = q.Where("muscle = ?", m)
	}
	if err := q.Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "读取动作库失败")
		return
	}
	ok(c, gin.H{"items": rows})
}

func (a *App) exerciseMap() map[uint]model.Exercise {
	var rows []model.Exercise
	a.db.Find(&rows)
	m := make(map[uint]model.Exercise, len(rows))
	for _, x := range rows {
		m[x.ID] = x
	}
	return m
}
