package config

import (
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

// Config 全部来自环境变量，方便直接塞进 docker-compose。
type Config struct {
	Addr       string // 监听地址，默认 :8080
	JWTSecret  string // JWT 签名密钥
	DBDriver   string // mysql | sqlite
	DSN        string // mysql DSN
	SQLitePath string // sqlite 文件路径（本地零依赖启动用）
	RedisAddr  string // 为空则用内存实现
	RedisPass  string
	RedisDB    int
	WebDir     string // 前端构建产物目录，配置后由后端一并托管静态页面
	Loc        *time.Location

	// 大模型：OpenAI 兼容接口（DeepSeek / 通义 compatible-mode 都可）。不配 key 时退回内置的本地教练模板。
	LLMBaseURL string
	LLMAPIKey  string
	LLMModel   string

	// 向量：不配 key 时用本地哈希向量（256 维），配了就用远程 embedding。
	EmbedBaseURL string
	EmbedAPIKey  string
	EmbedModel   string
}

func Load() Config {
	loadDotEnv()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	cfg := Config{
		Addr:       env("APP_ADDR", ":8080"),
		JWTSecret:  env("JWT_SECRET", "dev-secret-change-me"),
		DBDriver:   env("DB_DRIVER", "sqlite"),
		DSN:        env("DB_DSN", "root:root@tcp(127.0.0.1:3306)/fitcoach?charset=utf8mb4&parseTime=True&loc=Local"),
		SQLitePath: env("SQLITE_PATH", "data/fitcoach.db"),
		RedisAddr:  env("REDIS_ADDR", ""),
		RedisPass:  env("REDIS_PASSWORD", ""),
		WebDir:     env("WEB_DIR", ""),
		Loc:        loc,

		LLMBaseURL: env("LLM_BASE_URL", "https://api.deepseek.com/v1"),
		LLMAPIKey:  env("LLM_API_KEY", ""),
		// DeepSeek 官方价格表现在列的模型名是 deepseek-flash（默认）和 deepseek-v4-pro。
		// 更早的 deepseek-chat / deepseek-reasoner 已从文档下线：若调用报模型不存在，改这里。
		LLMModel: env("LLM_MODEL", "deepseek-flash"),

		EmbedBaseURL: env("EMBED_BASE_URL", "https://dashscope.aliyuncs.com/compatible-mode/v1"),
		EmbedAPIKey:  env("EMBED_API_KEY", ""),
		EmbedModel:   env("EMBED_MODEL", "text-embedding-v3"),
	}
	n, _ := strconv.Atoi(env("REDIS_DB", "0"))
	cfg.RedisDB = n
	return cfg
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// loadDotEnv 读取当前目录的 .env（存在才读），把 KEY=VALUE 写进进程环境变量。
// 优先级：真实环境变量 > .env > 代码默认值，所以 docker-compose 或命令行注入的值不会被文件覆盖。
// 这样本地开发只要把 key 放进 server/.env，不用每次改启动脚本。
func loadDotEnv() {
	raw, err := os.ReadFile(".env")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if k == "" || v == "" {
			continue
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}
