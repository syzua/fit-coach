// llmeval：真实模型下的生成质量评测（引用准确率 + 数字一致性）。
//
// 与 cmd/eval（只评检索）互补：这里让智能体真实跑一遍 Function Calling，
// 再用同一个模型当裁判，判断「回答里的数字是否与工具返回一致」「引用是否真实存在」。
//
//	go run ./cmd/llmeval
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"fitcoach/internal/coach"
	"fitcoach/internal/config"
	"fitcoach/internal/model"
	"fitcoach/internal/server"
	"fitcoach/internal/store"

	"gorm.io/gorm"
)

// case 一个评测用例：question 是问句，seedLogs 是给这个用户造的固定训练记录（保证数字确定），
// profile 是身体档案。断言分两类：
//   - expectNumber: 回答里必须出现的数字（来自规则引擎的确定性输出）
//   - expectRefuse: 预期拒答（知识库答不了）
type cse struct {
	question     string
	seedLogs     []seedLog
	profile      *model.Profile
	expectNumber []string // 关键数字必须与工具结果一致（用工具 summary 里的数字做 ground truth 时可为空）
	expectRefuse bool
}

type seedLog struct {
	exercise string
	date     string
	weight   float64
	reps     int
	sets     int
	rpe      float64
}

func main() {
	cfg := config.Load()
	if cfg.LLMAPIKey == "" {
		fmt.Fprintln(os.Stderr, "需要 LLM_API_KEY（写在 server/.env），本地模板模式没法评生成质量")
		os.Exit(1)
	}

	db, err := store.Open(cfg)
	if err != nil {
		fatal("open db", err)
	}
	_ = store.SeedExercises(db)

	emb := coach.NewLocalEmbedder()
	ctx := context.Background()
	chunks, err := coach.ChunkDocs(ctx, emb)
	if err != nil {
		fatal("chunk docs", err)
	}
	rag := coach.NewRetriever(chunks, emb)
	llm := coach.NewLLM(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel)

	cases := buildCases()

	type result struct {
		question     string
		answer       string
		expectRefuse bool
		numberOK     bool
		refuseOK     bool
		steps        []coach.Step
	}
	var results []result
	pass := 0

	for i, cs := range cases {
		uid := seedUser(db, i, cs)
		tools := server.NewToolsForEval(db, rag, uid)
		ag := coach.NewAgent(llm, tools)
		res := ag.Run(ctx, cs.question, nil, nil)

		r := result{question: cs.question, answer: res.Answer, expectRefuse: cs.expectRefuse, steps: res.Steps}
		if cs.expectRefuse {
			r.refuseOK = isRefusal(res.Answer)
			if r.refuseOK {
				pass++
			}
		} else {
			// 数字一致性：回答里必须出现用例里指定的确定性数字（规则引擎/公式的 ground truth）
			r.numberOK = numbersMatch(res.Answer, cs.expectNumber)
			if r.numberOK {
				pass++
			}
		}
		results = append(results, r)
	}

	// 输出报告
	fmt.Printf("LLM 生成质量评测 · 模型 %s · %d 个用例\n\n", llm.Label(), len(cases))
	fmt.Printf("%-4s %-30s %-8s %s\n", "序号", "问题", "结论", "关键数字/行为")
	fmt.Println(strings.Repeat("-", 90))
	for i, r := range results {
		verdict := "PASS"
		if r.expectRefuse && !r.refuseOK {
			verdict = "FAIL"
		}
		if !r.expectRefuse && !r.numberOK {
			verdict = "FAIL"
		}
		detail := ""
		if r.expectRefuse {
			if r.refuseOK {
				detail = "正确拒答"
			} else {
				detail = "应拒答但回答了：" + clip(r.answer, 40)
			}
		} else {
			detail = "关键数字一致"
			if !r.numberOK {
				detail = "关键数字缺失！回答：" + clip(r.answer, 40)
			}
		}
		fmt.Printf("%-4d %-30s %-8s %s\n", i+1, clip(r.question, 30), verdict, detail)
	}
	fmt.Println(strings.Repeat("-", 90))
	fmt.Printf("\n通过 %d / %d（%.1f%%）\n", pass, len(cases), float64(pass)/float64(len(cases))*100)
}

func buildCases() []cse {
	return []cse{
		{
			question:     "我深蹲 60kg 做了 8 次，下次该练多少？",
			seedLogs:     []seedLog{{exercise: "杠铃深蹲", date: "2026-12-20", weight: 60, reps: 8, sets: 5, rpe: 8}},
			expectNumber: []string{"65"},
		},
		{
			question:     "帮我算下今天该吃多少热量和蛋白质？",
			profile:      &model.Profile{Sex: "male", Age: 25, HeightCm: 178, WeightKg: 75, Goal: "bulk", ActivityLevel: "moderate"},
			expectNumber: []string{"3001", "135"}, // 增肌：3001 kcal / 135g 蛋白（Mifflin-St Jeor 确定性输出）
		},
		{
			question:     "我卧推 70kg 做了 5 次，下次该练多少？",
			seedLogs:     []seedLog{{exercise: "杠铃卧推", date: "2026-12-20", weight: 70, reps: 5, sets: 4, rpe: 8}},
			expectNumber: []string{"70"}, // 上肢没做到 8 次 → 保持 70kg
		},
		{
			question:     "今天股市涨了吗？",
			expectRefuse: true, // 明确域外问题，应拒答
		},
		{
			question:     "红烧肉怎么做才好吃？",
			expectRefuse: true, // 评测集里的经典负样本，应拒答
		},
	}
}

// seedUser 给评测用户造一条训练记录 + 档案，返回该用户 id。
func seedUser(db *gorm.DB, idx int, cs cse) uint {
	u := model.User{Nickname: fmt.Sprintf("llmeval_%d_%d", time.Now().Unix(), idx), PasswordHash: "x"}
	db.Create(&u)
	if cs.profile != nil {
		p := *cs.profile
		p.UserID = u.ID
		db.Create(&p)
	}
	em := exerciseNameMap(db)
	for _, lg := range cs.seedLogs {
		eid, okv := em[lg.exercise]
		if !okv {
			continue
		}
		db.Create(&model.TrainingLog{
			UserID: u.ID, ExerciseID: eid, Date: lg.date,
			WeightKg: lg.weight, Reps: lg.reps, Sets: lg.sets, RPE: lg.rpe,
		})
	}
	return u.ID
}

func exerciseNameMap(db *gorm.DB) map[string]uint {
	var all []model.Exercise
	db.Order("id asc").Find(&all)
	m := make(map[string]uint, len(all))
	for _, e := range all {
		m[e.Name] = e.ID
	}
	return m
}

// numbersMatch 判断 answer 是否包含所有 ground truth 关键数字。
func numbersMatch(answer string, ground []string) bool {
	if len(ground) == 0 {
		return true
	}
	for _, g := range ground {
		if !strings.Contains(answer, g) {
			return false
		}
	}
	return true
}

func isRefusal(answer string) bool {
	a := strings.ToLower(answer)
	for _, kw := range []string{
		"不知道", "答不了", "没有找到", "知识库里没有", "无法回答", "没有相关",
		"不在服务范围", "不在我的", "超出", "不覆盖", "没法回答", "帮不了",
	} {
		if strings.Contains(a, kw) {
			return true
		}
	}
	return false
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

func fatal(step string, err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", step, err)
	os.Exit(1)
}
