// llmcheck 用真实模型验证一遍智能体链路（不依赖数据库和 HTTP 服务）。
//
// 用法（在 server 目录下）：
//
//	go run ./cmd/llmcheck                      # 读 server/.env 里的 LLM_API_KEY
//	LLM_API_KEY=sk-xxx go run ./cmd/llmcheck   # 或者临时注入
//
// 做两件事：
//  1. 普通一轮问答：验证 key / 网络 / 模型名，测首字延迟与 token
//  2. 完整的 Agent 工具循环：模型自己决定调工具、程序执行、结果回填、模型写最终回答
//
// 工具用桩实现（不连数据库），只验证协议与编排，数字是固定样例：
// 深蹲 60kg × 8 次 @RPE8 → 65kg × 5 × 5；每日 3001 kcal / 蛋白 135g。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"fitcoach/internal/coach"
	"fitcoach/internal/config"
)

// sampleTools 是 coach.Toolbox 的桩：工具定义与线上一致，只是结果写死，方便脱离数据库验证。
type sampleTools struct {
	refs []coach.Hit
}

func (t *sampleTools) Specs() []coach.ToolSpec {
	return []coach.ToolSpec{
		{
			Name:        "get_training_history",
			Description: "查询当前用户某个动作最近的训练记录（日期、重量、次数、组数、RPE）。exercise 留空表示最近一次训练的动作。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"exercise": map[string]any{"type": "string", "description": "动作名称，例如 杠铃深蹲"},
					"limit":    map[string]any{"type": "integer", "description": "返回最近几条记录，默认 5"},
				},
			},
		},
		{
			Name:        "recommend_next_load",
			Description: "按渐进超负荷规则，根据该动作的训练历史计算下次的重量、组数、次数和理由。数字由规则引擎算出，回答时必须原样引用。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"exercise": map[string]any{"type": "string", "description": "动作名称，例如 杠铃深蹲"},
				},
			},
		},
		{
			Name:        "calc_nutrition",
			Description: "根据当前用户的身体档案计算每日热量与蛋白质、碳水、脂肪目标。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "search_knowledge_base",
			Description: "在健身知识库中检索相关片段，返回带编号 [1][2]… 的原文。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "检索用的关键词或问题"},
					"top_k": map[string]any{"type": "integer", "description": "候选数量，默认 4"},
				},
				"required": []string{"query"},
			},
		},
	}
}

func (t *sampleTools) Call(_ context.Context, name string, _ map[string]any) coach.ToolOutcome {
	switch name {
	case "get_training_history":
		return coach.ToolOutcome{
			Content: `{"exercise":"杠铃深蹲","total_sessions":3,"recent_sessions":[` +
				`{"date":"2026-12-15","weight_kg":55,"sets":5,"reps":8,"rpe":7},` +
				`{"date":"2026-12-19","weight_kg":55,"sets":5,"reps":8,"rpe":8},` +
				`{"date":"2026-12-23","weight_kg":60,"sets":5,"reps":8,"rpe":8}]}`,
			Summary: "杠铃深蹲 共 3 次记录，最近 2026-12-23 做 60 kg × 8 次 × 5 组（RPE 8）",
		}
	case "recommend_next_load":
		return coach.ToolOutcome{
			Content: `{"exercise":"杠铃深蹲","muscle":"下肢","increment_kg":5,"next":` +
				`{"weight_kg":65,"sets":5,"reps":5,"action":"up","reason":"上次 60 kg 做到 8 次且 RPE 8（<9.5），触发加重：下肢 +5 kg，次数回落到 5 次重新往上爬"}}`,
			Summary: "杠铃深蹲 下次建议 65 kg，5 组 × 5 次（加重）。上次 60 kg 做到 8 次且 RPE 8（<9.5），触发加重：下肢 +5 kg，次数回落到 5 次重新往上爬",
		}
	case "calc_nutrition":
		nut := coach.Nutrition{BMR: 1731, TDEE: 2683, Calories: 3001, ProteinG: 135, CarbsG: 393, FatG: 80, Goal: "muscle_gain"}
		b, _ := json.Marshal(map[string]any{"nutrition": nut})
		return coach.ToolOutcome{
			Content: string(b),
			Summary: "每日 3001 kcal，蛋白 135 g、碳水 393 g、脂肪 80 g（增肌，维持热量 2683 kcal）",
		}
	case "search_knowledge_base":
		hit := coach.Hit{
			Doc:     "渐进超负荷",
			Heading: "什么时候该加重",
			Content: "同一重量下，当你在所有正式组都做到目标次数上限（通常 8 次）且 RPE 不高于 8.5，下一次就加重 2.5–5 kg，并把次数回落到 5 次重新往上爬。",
			Score:   0.62,
		}
		t.refs = append(t.refs, hit)
		return coach.ToolOutcome{
			Content:   fmt.Sprintf("[%d] 《%s · %s》：%s", len(t.refs), hit.Doc, hit.Heading, hit.Content),
			Summary:   fmt.Sprintf("命中《%s · %s》", hit.Doc, hit.Heading),
			Citations: []coach.Hit{hit},
		}
	}
	return coach.ToolOutcome{Content: `{"error":"未知工具"}`, Summary: "未知工具 " + name, Error: "unknown tool"}
}

func main() {
	cfg := config.Load()
	if cfg.LLMAPIKey == "" {
		fmt.Println("没有检测到 LLM_API_KEY。")
		fmt.Println("把 key 写进 server/.env（复制 .env.example 改名），或临时执行：")
		fmt.Println(`  LLM_API_KEY=sk-xxx go run ./cmd/llmcheck`)
		os.Exit(1)
	}
	key := cfg.LLMAPIKey
	if len(key) > 12 {
		key = key[:4] + "****" + key[len(key)-4:]
	} else {
		key = "****"
	}
	llm := coach.NewLLM(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel)
	fmt.Printf("模型 %s · 入口 %s · key %s\n", llm.Label(), llm.BaseURL, key)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	failed := false

	// 1) 最基础的一问一答：验证 key、网络、模型名，测首字延迟
	fmt.Println("\n【1】连通性 / 延迟 / token")
	start := time.Now()
	firstMS := int64(0)
	reply, err := llm.ChatStream(ctx, []map[string]any{
		{"role": "user", "content": "用一句中文打个招呼，不超过 20 个字。"},
	}, nil, func(string) {
		if firstMS == 0 {
			firstMS = time.Since(start).Milliseconds()
		}
	})
	if err != nil {
		failed = true
		fmt.Printf("  失败：%v\n", explain(err))
	} else {
		fmt.Printf("  首字 %d ms · 总耗时 %d ms · tokens %d（入 %d / 出 %d）\n",
			firstMS, time.Since(start).Milliseconds(), reply.Usage.TotalTokens, reply.Usage.PromptTokens, reply.Usage.CompletionTokens)
		fmt.Printf("  回复：%s\n", reply.Content)
	}

	// 2) 工具循环：问一句同时需要「算下次重量 + 算营养 + 查知识库」的话
	fmt.Println("\n【2】Function Calling 智能体（工具用固定样例，不连数据库）")
	if !failed {
		ag := coach.NewAgent(llm, &sampleTools{})
		start = time.Now()
		firstMS = 0
		res := ag.Run(ctx, "我深蹲 60kg 做了 8 次，下次该练多少？今天怎么吃？", nil, func(ev coach.Event) {
			if ev.Type == "delta" && firstMS == 0 {
				firstMS = time.Since(start).Milliseconds()
			}
		})
		if res.Source == "local-fallback" {
			failed = true
			fmt.Println("  失败了：模型调用没成功，走了本地兜底。")
		}
		fmt.Printf("  回答来源 %s · %d 轮 · 首字 %d ms · 总耗时 %d ms · tokens %d（入 %d / 出 %d）\n",
			res.Source, res.Rounds, firstMS, time.Since(start).Milliseconds(),
			res.Usage.TotalTokens, res.Usage.PromptTokens, res.Usage.CompletionTokens)
		for i, s := range res.Steps {
			state := "ok"
			if s.Error != "" {
				state = "failed: " + s.Error
			}
			fmt.Printf("  步骤 %d：%s（%s，%d ms）→ %s\n", i+1, s.Tool, state, s.MS, s.Summary)
		}
		names := make([]string, 0, len(res.Steps))
		for _, s := range res.Steps {
			names = append(names, s.Tool)
		}
		fmt.Printf("  调过的工具：%s\n", strings.Join(names, "、"))
		fmt.Printf("  回答：\n%s\n", indent(res.Answer))
		if len(res.Steps) == 0 {
			fmt.Println("  ⚠ 模型没有调用任何工具（可能是没配 key 或模型不支持 function calling）")
		}
		if !strings.Contains(res.Answer, "65") {
			fmt.Println("  ⚠ 回答里没有出现工具算出的 65 kg，检查模型是否遵守了「数字原样引用」")
		}
	}

	if failed {
		fmt.Println("\n结果：未通过，按上面的错误排查。")
		os.Exit(1)
	}
	fmt.Println("\n结果：DeepSeek 真实调用正常。")
}

// explain 把常见的失败翻译成可执行的排查建议。
func explain(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "401"):
		return s + "（key 无效或已过期，检查 server/.env 里的 LLM_API_KEY）"
	case strings.Contains(s, "402"):
		return s + "（账户余额不足，去 DeepSeek 控制台充值）"
	case strings.Contains(s, "429"):
		return s + "（触发限流，稍后再试）"
	case strings.Contains(s, "400") || strings.Contains(s, "422") || strings.Contains(s, "model"):
		return s + "（检查 LLM_MODEL 是否为官方当前模型名，例如 deepseek-flash / deepseek-v4-pro）"
	case errors.Is(err, context.DeadlineExceeded):
		return s + "（超时：网络或模型响应过慢）"
	}
	return s
}

func indent(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}
