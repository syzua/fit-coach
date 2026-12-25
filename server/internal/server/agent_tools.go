package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"fitcoach/internal/coach"
	"fitcoach/internal/model"
)

// fitTools 把当前用户的数据包装成智能体能调用的 4 个工具。
// 每个请求 new 一个，保证 refs（知识库引用编号）只在本次对话内连续。
type fitTools struct {
	a    *App
	uid  uint
	refs []coach.Hit
}

func (a *App) newTools(uid uint) *fitTools {
	return &fitTools{a: a, uid: uid}
}

// NewToolsForEval 供评测/测试命令按用户 id 构造工具集（不经过 HTTP 中间件）。
// 需要 db（读训练记录/档案）与 rag（知识库检索）。
func NewToolsForEval(db *gorm.DB, rag *coach.Retriever, uid uint) coach.Toolbox {
	return &fitTools{a: &App{db: db, rag: rag}, uid: uid}
}

func (t *fitTools) Specs() []coach.ToolSpec {
	return []coach.ToolSpec{
		{
			Name:        "get_training_history",
			Description: "查询当前用户某个动作最近的训练记录（日期、重量、次数、组数、RPE）。exercise 留空表示最近一次训练的动作。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"exercise": map[string]any{"type": "string", "description": "动作名称，例如 杠铃深蹲、硬拉；不填则取最近练的动作"},
					"limit":    map[string]any{"type": "integer", "description": "返回最近几条记录，默认 5，最多 10"},
				},
			},
		},
		{
			Name:        "recommend_next_load",
			Description: "按渐进超负荷规则，根据该动作的训练历史计算下次的重量、组数、次数和理由。数字由规则引擎算出，回答时必须原样引用。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"exercise": map[string]any{"type": "string", "description": "动作名称，例如 杠铃深蹲、硬拉；不填则取最近练的动作"},
				},
			},
		},
		{
			Name:        "calc_nutrition",
			Description: "根据当前用户的身体档案（性别、年龄、身高、体重、目标、活动量）计算每日热量与蛋白质、碳水、脂肪目标。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "search_knowledge_base",
			Description: "在健身知识库（渐进超负荷、训练重量与次数、蛋白质、增肌与减脂饮食、训练频率、平台期与减载、热身与受伤预防、恢复与睡眠、训练前后饮食与补剂）中检索相关片段，返回带编号 [1][2]… 的原文。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "检索用的关键词或问题"},
					"top_k": map[string]any{"type": "integer", "description": "候选数量，默认 4，最多 6"},
				},
				"required": []string{"query"},
			},
		},
	}
}

func (t *fitTools) Call(ctx context.Context, name string, args map[string]any) coach.ToolOutcome {
	switch name {
	case "get_training_history":
		return t.history(args)
	case "recommend_next_load":
		return t.nextLoad(args)
	case "calc_nutrition":
		return t.nutrition()
	case "search_knowledge_base":
		return t.search(ctx, args)
	}
	return coach.ToolOutcome{
		Content: fmt.Sprintf(`{"error":"不存在名为 %s 的工具"}`, name),
		Summary: "未知工具 " + name,
		Error:   "unknown tool",
	}
}

func (t *fitTools) history(args map[string]any) coach.ToolOutcome {
	ex, okv := t.a.resolveExercise(t.uid, strArg(args, "exercise"))
	if !okv {
		return exerciseNotFound(args)
	}
	sessions := t.a.sessionsFor(t.uid, ex.ID)
	if len(sessions) == 0 {
		return coach.ToolOutcome{
			Content: fmt.Sprintf(`{"error":"%s 还没有训练记录"}`, ex.Name),
			Summary: ex.Name + " 还没有训练记录",
			Error:   "no records",
		}
	}
	limit := intArg(args, "limit", 5)
	if limit < 1 {
		limit = 1
	}
	if limit > 10 {
		limit = 10
	}
	recent := tailSessions(sessions, limit)
	content, _ := json.Marshal(map[string]any{
		"exercise":        ex.Name,
		"muscle":          muscleLabel[ex.Muscle],
		"total_sessions":  len(sessions),
		"recent_sessions": recent,
	})
	last := sessions[len(sessions)-1]
	summary := fmt.Sprintf("%s 共 %d 次记录，最近 %s 做 %s kg × %d 次 × %d 组%s",
		ex.Name, len(sessions), last.Date, fmtNum(last.WeightKg), last.Reps, last.Sets, rpePart(last.RPE))
	return coach.ToolOutcome{Content: string(content), Summary: summary}
}

func (t *fitTools) nextLoad(args map[string]any) coach.ToolOutcome {
	ex, okv := t.a.resolveExercise(t.uid, strArg(args, "exercise"))
	if !okv {
		return exerciseNotFound(args)
	}
	sessions := t.a.sessionsFor(t.uid, ex.ID)
	if len(sessions) == 0 {
		return coach.ToolOutcome{
			Content: fmt.Sprintf(`{"error":"%s 还没有训练记录，无法按历史推荐重量，可以先记录一次训练"}`, ex.Name),
			Summary: ex.Name + " 还没有训练记录，先记一次再来问",
			Error:   "no records",
		}
	}
	inc := 2.5
	if ex.Muscle == "legs" {
		inc = 5
	}
	next := coach.NextWeight(sessions, inc)
	content, _ := json.Marshal(map[string]any{
		"exercise":     ex.Name,
		"muscle":       muscleLabel[ex.Muscle],
		"increment_kg": inc,
		"next":         next,
		"recent":       tailSessions(sessions, 3),
	})
	summary := fmt.Sprintf("%s 下次建议 %s kg，%d 组 × %d 次（%s）。%s",
		ex.Name, fmtNum(next.WeightKg), next.Sets, next.Reps, actionLabel[next.Action], next.Reason)
	return coach.ToolOutcome{Content: string(content), Summary: summary}
}

func (t *fitTools) nutrition() coach.ToolOutcome {
	p := t.a.loadProfile(t.uid)
	if p == nil {
		return coach.ToolOutcome{
			Content: `{"error":"当前用户还没有填写身体档案（性别、年龄、身高、体重、目标、活动量），无法计算热量","hint":"请先去「我的」页填写身体档案"}`,
			Summary: "还没填身体档案，算不出每日热量",
			Error:   "no profile",
		}
	}
	nut := coach.CalcNutrition(*p)
	content, _ := json.Marshal(map[string]any{
		"nutrition": nut,
		"profile": map[string]any{
			"sex":        sexLabel[p.Sex],
			"age":        p.Age,
			"height_cm":  p.HeightCm,
			"weight_kg":  p.WeightKg,
			"goal":       goalLabel[p.Goal],
			"activity":   activityLabel[p.ActivityLevel],
			"updated_at": p.UpdatedAt.Format("2006-01-02"),
		},
	})
	summary := fmt.Sprintf("每日 %s kcal，蛋白 %s g、碳水 %s g、脂肪 %s g（%s，维持热量 %s kcal）。%s",
		fmtNum(nut.Calories), fmtNum(nut.ProteinG), fmtNum(nut.CarbsG), fmtNum(nut.FatG),
		goalLabel[p.Goal], fmtNum(nut.TDEE), dietTip(p.Goal))
	return coach.ToolOutcome{Content: string(content), Summary: summary}
}

func (t *fitTools) search(ctx context.Context, args map[string]any) coach.ToolOutcome {
	q := strings.TrimSpace(strArg(args, "query"))
	if q == "" {
		return coach.ToolOutcome{
			Content: `{"error":"query 不能为空"}`,
			Summary: "检索词为空",
			Error:   "empty query",
		}
	}
	k := intArg(args, "top_k", 4)
	if k < 1 {
		k = 1
	}
	if k > 6 {
		k = 6
	}
	kept := t.a.rag.SearchRelevant(ctx, q, k)
	if len(kept) > 3 {
		kept = kept[:3]
	}
	if len(kept) == 0 {
		return coach.ToolOutcome{Content: "知识库没有找到和这个检索词相关的内容。", Summary: "知识库没有命中相关内容"}
	}
	lines := make([]string, 0, len(kept))
	fresh := make([]coach.Hit, 0, len(kept))
	for _, h := range kept {
		idx := -1
		for i, old := range t.refs {
			if old.Doc == h.Doc && old.Heading == h.Heading && old.Content == h.Content {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.refs = append(t.refs, h)
			fresh = append(fresh, h)
			idx = len(t.refs) - 1
		}
		lines = append(lines, fmt.Sprintf("[%d] 《%s · %s》：%s", idx+1, h.Doc, h.Heading, h.Content))
	}
	summary := fmt.Sprintf("命中《%s · %s》", kept[0].Doc, kept[0].Heading)
	if len(kept) > 1 {
		summary += fmt.Sprintf(" 等 %d 条", len(kept))
	}
	return coach.ToolOutcome{Content: strings.Join(lines, "\n"), Summary: summary, Citations: fresh}
}

// resolveExercise 把模型或用户给的字符串解析成动作，支持三种说法：
// 精确名（杠铃深蹲）→ 整句里提到完整名（我杠铃深蹲 60kg）→ 提到简称（深蹲 / 卧推 / 硬拉）。
// text 为空时取最近一次训练记录的动作。
func (a *App) resolveExercise(uid uint, text string) (model.Exercise, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		var last model.TrainingLog
		if err := a.db.Where("user_id = ?", uid).Order("date desc, created_at desc, id desc").First(&last).Error; err != nil {
			return model.Exercise{}, false
		}
		ex, okv := a.exerciseMap()[last.ExerciseID]
		return ex, okv
	}
	var all []model.Exercise
	a.db.Order("id asc").Find(&all)
	best := model.Exercise{}
	bestScore := 0
	for _, e := range all {
		for _, form := range exerciseForms(e.Name) {
			score := 0
			switch {
			case text == form:
				score = 1000
			case strings.Contains(text, form):
				score = 100 + 10*len([]rune(form)) // 越长的别名越具体，优先（哑铃卧推 > 卧推）
			}
			if score > bestScore {
				best, bestScore = e, score
			}
		}
	}
	return best, bestScore > 0
}

// exerciseForms 生成一个动作的别名：全名 + 逐层去掉器械/姿势前缀后的简称。
// 例：上斜哑铃卧推 → 上斜哑铃卧推 / 哑铃卧推 / 卧推；罗马尼亚硬拉 → 罗马尼亚硬拉 / 硬拉。
var exercisePrefixes = []string{"上斜", "下斜", "杠铃", "哑铃", "站姿", "坐姿", "罗马尼亚", "保加利亚", "悬垂", "双杠", "高位", "绳索", "器械", "平板", "史密斯机"}

func exerciseForms(name string) []string {
	forms := []string{name}
	cur := name
	for {
		trimmed := ""
		for _, p := range exercisePrefixes {
			if strings.HasPrefix(cur, p) {
				rest := strings.TrimPrefix(cur, p)
				if len([]rune(rest)) >= 2 {
					trimmed = rest
				}
				break
			}
		}
		if trimmed == "" || trimmed == cur {
			break
		}
		forms = append(forms, trimmed)
		cur = trimmed
	}
	return forms
}

func exerciseNotFound(args map[string]any) coach.ToolOutcome {
	asked := strings.TrimSpace(strArg(args, "exercise"))
	if asked == "" {
		asked = "（未指定）"
	}
	return coach.ToolOutcome{
		Content: `{"error":"没有找到对应的动作，请从动作库里选一个常见的复合动作再调用"}`,
		Summary: fmt.Sprintf("没找到动作「%s」", clip(asked, 14)),
		Error:   "exercise not found",
	}
}

func strArg(args map[string]any, key string) string {
	if v, okv := args[key]; okv {
		if s, ok2 := v.(string); ok2 {
			return s
		}
	}
	return ""
}

func intArg(args map[string]any, key string, def int) int {
	v, okv := args[key]
	if !okv {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return def
}

func rpePart(rpe float64) string {
	if rpe > 0 {
		return fmt.Sprintf("（RPE %.1f）", rpe)
	}
	return ""
}

var actionLabel = map[string]string{"up": "加重", "hold": "保持", "deload": "减载", "start": "开始"}

func dietTip(goal string) string {
	switch goal {
	case "bulk":
		return "增肌期训练后可以加一餐（比如 300 ml 牛奶 + 1 根香蕉 + 2 个鸡蛋），把热量盈余补上。"
	case "cut":
		return "减脂期每餐先吃一份蛋白质和蔬菜，主食控制在一拳左右，训练后别再额外加餐。"
	default:
		return "三餐规律，每餐都有一掌心大小的蛋白质，训练日主食可以多半个拳头。"
	}
}
