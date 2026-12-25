package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"gorm.io/gorm"

	"fitcoach/internal/cache"
	"fitcoach/internal/coach"
	"fitcoach/internal/config"
	"fitcoach/internal/model"
	"fitcoach/internal/server"
	"fitcoach/internal/store"
)

func main() {
	cfg := config.Load()

	db, err := store.Open(cfg)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	if err := store.SeedExercises(db); err != nil {
		log.Fatalf("seed exercises: %v", err)
	}

	var streak cache.StreakStore
	if cfg.RedisAddr != "" {
		streak = cache.NewRedisStreak(cfg.RedisAddr, cfg.RedisPass, cfg.RedisDB)
		log.Printf("streak store: redis %s", cfg.RedisAddr)
	} else {
		streak = cache.NewMemStreak()
		log.Printf("streak store: in-memory (set REDIS_ADDR to use redis)")
	}
	defer streak.Close()

	// 向量：没配远程 key 就用本地哈希向量；配了就用远程 embedding。
	var emb coach.Embedder = coach.NewLocalEmbedder()
	if cfg.EmbedAPIKey != "" {
		emb = coach.NewRemoteEmbedder(cfg.EmbedBaseURL, cfg.EmbedAPIKey, cfg.EmbedModel)
	}

	rag, err := loadKB(db, emb)
	if err != nil {
		log.Fatalf("load knowledge base: %v", err)
	}
	log.Printf("knowledge base ready: %d chunks (embedder=%s)", rag.Len(), emb.Label())

	llm := coach.NewLLM(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel)
	if llm.Enabled() {
		log.Printf("llm: %s @ %s", llm.Label(), cfg.LLMBaseURL)
	} else {
		log.Printf("llm: not configured (LLM_API_KEY empty), using local coach template")
	}

	app := server.New(cfg, db, streak, emb, rag, llm)
	log.Printf("fit-coach server listening on %s (db=%s)", cfg.Addr, cfg.DBDriver)
	if err := app.Router().Run(cfg.Addr); err != nil {
		log.Fatalf("server exit: %v", err)
	}
}

// loadKB 首次启动时把内嵌知识库切块、向量化后落库；之后直接读库。
func loadKB(db *gorm.DB, emb coach.Embedder) (*coach.Retriever, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var cnt int64
	if err := db.Model(&model.KBChunk{}).Count(&cnt).Error; err != nil {
		return nil, err
	}
	if cnt == 0 {
		chunks, err := coach.ChunkDocs(ctx, emb)
		if err != nil {
			return nil, err
		}
		rows := make([]model.KBChunk, 0, len(chunks))
		for _, ch := range chunks {
			vec, err := json.Marshal(ch.Vector)
			if err != nil {
				return nil, err
			}
			rows = append(rows, model.KBChunk{Doc: ch.Doc, Heading: ch.Heading, Content: ch.Content, Vector: string(vec), Dim: len(ch.Vector)})
		}
		if err := db.Create(&rows).Error; err != nil {
			return nil, err
		}
	}

	var rows []model.KBChunk
	if err := db.Find(&rows).Error; err != nil {
		return nil, err
	}
	chunks := make([]coach.Chunk, 0, len(rows))
	for _, r := range rows {
		var vec []float32
		if err := json.Unmarshal([]byte(r.Vector), &vec); err != nil {
			return nil, errors.New("kb chunk vector decode failed: " + err.Error())
		}
		chunks = append(chunks, coach.Chunk{Doc: r.Doc, Heading: r.Heading, Content: r.Content, Vector: vec})
	}
	return coach.NewRetriever(chunks, emb), nil
}
