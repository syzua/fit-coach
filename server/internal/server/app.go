package server

import (
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"fitcoach/internal/cache"
	"fitcoach/internal/coach"
	"fitcoach/internal/config"
	"fitcoach/internal/model"
)

type App struct {
	cfg    config.Config
	db     *gorm.DB
	streak cache.StreakStore
	emb    coach.Embedder
	rag    *coach.Retriever
	llm    *coach.LLM
}

func New(cfg config.Config, db *gorm.DB, streak cache.StreakStore, emb coach.Embedder, rag *coach.Retriever, llm *coach.LLM) *App {
	return &App{cfg: cfg, db: db, streak: streak, emb: emb, rag: rag, llm: llm}
}

func (a *App) Router() *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery(), cors())

	r.GET("/healthz", func(c *gin.Context) {
		ok(c, gin.H{"status": "up", "llm": a.llm.Label(), "embed": a.emb.Label(), "kb_chunks": a.rag.Len()})
	})

	api := r.Group("/api")
	api.POST("/auth/register", a.register)
	api.POST("/auth/login", a.login)

	priv := api.Group("", a.authRequired())
	priv.GET("/profile", a.getProfile)
	priv.PUT("/profile", a.putProfile)
	priv.GET("/exercises", a.listExercises)
	priv.GET("/logs", a.listLogs)
	priv.POST("/logs", a.createLog)
	priv.DELETE("/logs/:id", a.deleteLog)
	priv.POST("/import/fitday", a.importFitDay)
	priv.GET("/body", a.listBodyMetrics)
	priv.POST("/body", a.recordBodyMetric)
	priv.DELETE("/body/:id", a.deleteBodyMetric)
	priv.GET("/dashboard", a.dashboard)
	priv.POST("/ai/coach", a.coachAdvice)
	priv.POST("/ai/ask", a.ask)
	priv.POST("/ai/agent", a.agentPlan)
	priv.POST("/ai/agent/stream", a.agentStream)
	priv.GET("/sessions", a.listSessions)
	priv.GET("/sessions/:id", a.getSession)
	priv.DELETE("/sessions/:id", a.deleteSession)

	// 配置了 WEB_DIR 就顺手托管前端构建产物：一个进程 + 一个端口即可对外服务。
	webDir := a.cfg.WebDir
	hasWeb := false
	if webDir != "" {
		if st, err := os.Stat(webDir); err == nil && st.IsDir() {
			hasWeb = true
			r.Static("/assets", filepath.Join(webDir, "assets"))
			r.StaticFile("/index.html", filepath.Join(webDir, "index.html"))
		}
	}
	r.NoRoute(func(c *gin.Context) {
		if hasWeb && !strings.HasPrefix(c.Request.URL.Path, "/api") {
			c.File(filepath.Join(webDir, "index.html"))
			return
		}
		fail(c, http.StatusNotFound, "接口不存在")
	})
	return r
}

func cors() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func ok(c *gin.Context, data any) { c.JSON(http.StatusOK, data) }

func fail(c *gin.Context, status int, msg string) { c.JSON(status, gin.H{"error": msg}) }

func itoa(u uint) string { return strconv.FormatUint(uint64(u), 10) }

func atoi(s string) (uint, error) {
	n, err := strconv.ParseUint(s, 10, 64)
	return uint(n), err
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func (a *App) today() string { return time.Now().In(a.cfg.Loc).Format("2006-01-02") }

func now() time.Time { return time.Now() }

// todayTime 今天的 0 点（按配置时区），只用来做日期差计算。
func (a *App) todayTime() time.Time {
	n := time.Now().In(a.cfg.Loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, a.cfg.Loc)
}

func (a *App) currentUser(c *gin.Context) (*model.User, bool) {
	var u model.User
	if err := a.db.First(&u, uidOf(c)).Error; err != nil {
		fail(c, http.StatusUnauthorized, "用户不存在，请重新登录")
		return nil, false
	}
	return &u, true
}

// weekRange 返回本周一到周日的日期串。
func (a *App) weekRange(td time.Time) (string, string) {
	offset := (int(td.Weekday()) + 6) % 7
	start := td.AddDate(0, 0, -offset)
	return start.Format("2006-01-02"), start.AddDate(0, 0, 6).Format("2006-01-02")
}
