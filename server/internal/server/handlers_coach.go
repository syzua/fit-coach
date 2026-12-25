package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"fitcoach/internal/coach"
	"fitcoach/internal/model"
)

var (
	sexLabel      = map[string]string{"male": "男", "female": "女"}
	goalLabel     = map[string]string{"cut": "减脂", "maintain": "维持体重", "bulk": "增肌"}
	activityLabel = map[string]string{"sedentary": "久坐", "light": "轻度活动", "moderate": "中等活动", "high": "高强度活动"}
)

const coachSystemPrompt = `你是一名严谨的健身教练，负责把已经算好的结论解释给训练者听。必须遵守：
1. 下次重量、次数、组数、每日热量和营养素数字已经由程序算好，必须原样引用，禁止修改、重算或给出不同的数字。
2. 只输出两段纯文本，第一段以「下次怎么练：」开头，解释为什么这样安排；第二段以「今天怎么吃：」开头，结合营养目标给 2 到 3 条具体、日常买得到的食物建议。
3. 总字数 180 字以内，中文，不要 Markdown 标题和列表符号，不要表情符号。
4. 可以参考给出的知识库资料，但不要编造资料之外的研究或数据。`

const ragSystemPrompt = `你是一名健身知识库问答助手。只能依据用户提供的资料回答问题，不要使用资料以外的结论。要求：
1. 用中文回答，150 字以内。
2. 引用资料时在句子末尾标注对应编号，例如 [1]。
3. 如果资料不足以回答，直接回答「知识库里没有相关内容，建议咨询专业人士」。
4. 不要编造资料里没有出现的数字。`

type coachExercise struct {
	ID         uint   `json:"id"`
	Name       string `json:"name"`
	Muscle     string `json:"muscle"`
	IsCompound bool   `json:"is_compound"`
}

type coachResp struct {
	Exercise  coachExercise   `json:"exercise"`
	History   []coach.Session `json:"history"`
	Next      coach.Next      `json:"next"`
	Nutrition coach.Nutrition `json:"nutrition"`
	Advice    string          `json:"advice"`
	Source    string          `json:"source"`
	Citations []coach.Hit     `json:"citations"`
	CreatedAt time.Time       `json:"created_at"`
}

// sessionsFor 把某个动作的训练记录按天汇总成训练历史（同一天多条取重量最大的一条）。
func (a *App) sessionsFor(uid, exID uint) []coach.Session {
	var logs []model.TrainingLog
	a.db.Where("user_id = ? AND exercise_id = ?", uid, exID).Order("date asc, created_at asc, id asc").Find(&logs)
	byDate := map[string]coach.Session{}
	var order []string
	for _, l := range logs {
		cur, exists := byDate[l.Date]
		if !exists {
			order = append(order, l.Date)
		}
		if !exists || l.WeightKg >= cur.WeightKg {
			byDate[l.Date] = coach.Session{Date: l.Date, WeightKg: l.WeightKg, Reps: l.Reps, Sets: l.Sets, RPE: l.RPE}
		}
	}
	out := make([]coach.Session, 0, len(order))
	for _, d := range order {
		out = append(out, byDate[d])
	}
	return out
}

func (a *App) coachAdvice(c *gin.Context) {
	u, okk := a.currentUser(c)
	if !okk {
		return
	}
	var req struct {
		ExerciseID uint `json:"exercise_id"`
	}
	// 允许空 body：不传就用最近练的动作；但传了非法 JSON 或字段类型不对要报错
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}

	p := a.loadProfile(u.ID)
	if p == nil {
		fail(c, http.StatusBadRequest, "先在「我的」里填好身高、体重和训练目标，教练才算得出热量和饮食建议")
		return
	}
	em := a.exerciseMap()
	var ex model.Exercise
	if req.ExerciseID != 0 {
		found, exists := em[req.ExerciseID]
		if !exists {
			fail(c, http.StatusBadRequest, "动作不存在")
			return
		}
		ex = found
	} else {
		var last model.TrainingLog
		if err := a.db.Where("user_id = ?", u.ID).Order("date desc, created_at desc, id desc").First(&last).Error; err != nil {
			fail(c, http.StatusBadRequest, "先记录一次训练，教练才有数据可以看")
			return
		}
		ex = em[last.ExerciseID]
	}
	sessions := a.sessionsFor(u.ID, ex.ID)
	if len(sessions) == 0 {
		fail(c, http.StatusBadRequest, "这个动作还没有训练记录，先记一次再来问教练")
		return
	}

	inc := 2.5
	if ex.Muscle == "legs" {
		inc = 5 // 下肢动作加重幅度更大
	}
	next := coach.NextWeight(sessions, inc)
	nut := coach.CalcNutrition(*p)

	ctx := c.Request.Context()
	hits := a.rag.SearchRelevant(ctx, ex.Name+" 训练重量 渐进超负荷 蛋白质 饮食 恢复", 2)

	advice, source := a.composeAdvice(ctx, p, ex, sessions, next, nut, hits)

	now := time.Now()
	resp := coachResp{
		Exercise:  coachExercise{ID: ex.ID, Name: ex.Name, Muscle: ex.Muscle, IsCompound: ex.IsCompound},
		History:   tailSessions(sessions, 5),
		Next:      next,
		Nutrition: nut,
		Advice:    advice,
		Source:    source,
		Citations: hits,
		CreatedAt: now,
	}
	if raw, err := json.Marshal(resp); err == nil {
		_ = a.db.Create(&model.Advice{UserID: u.ID, ExerciseID: ex.ID, Payload: string(raw), Source: source, CreatedAt: now}).Error
	}
	ok(c, resp)
}

// composeAdvice 模型可用就让模型写解释，失败或没配 key 就退回本地模板；数字始终来自规则计算。
func (a *App) composeAdvice(ctx context.Context, p *model.Profile, ex model.Exercise, sessions []coach.Session, next coach.Next, nut coach.Nutrition, hits []coach.Hit) (string, string) {
	local := localAdviceText(ex, next, nut, hits)
	if !a.llm.Enabled() {
		return local, "local"
	}
	prompt := buildCoachPrompt(p, ex, sessions, next, nut, hits)
	text, err := a.llm.Chat(ctx, coachSystemPrompt, prompt)
	if err != nil {
		log.Printf("llm coach failed, fallback to local: %v", err)
		return local, "local-fallback"
	}
	return text, a.llm.Label()
}

func buildCoachPrompt(p *model.Profile, ex model.Exercise, sessions []coach.Session, next coach.Next, nut coach.Nutrition, hits []coach.Hit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "训练者：%s，%d 岁，身高 %.0f cm，体重 %.1f kg，目标%s，日常活动量%s。\n",
		sexLabel[p.Sex], p.Age, p.HeightCm, p.WeightKg, goalLabel[p.Goal], activityLabel[p.ActivityLevel])
	fmt.Fprintf(&b, "营养计算结果：每日 %.0f kcal，蛋白质 %.0f g，碳水 %.0f g，脂肪 %.0f g（基础代谢 %.0f kcal，维持热量 %.0f kcal）。\n",
		nut.Calories, nut.ProteinG, nut.CarbsG, nut.FatG, nut.BMR, nut.TDEE)
	kind := "孤立动作"
	if ex.IsCompound {
		kind = "复合动作"
	}
	fmt.Fprintf(&b, "动作：%s（%s，%s）。最近 %d 次训练记录：\n", ex.Name, muscleLabel[ex.Muscle], kind, len(sessions))
	for _, s := range tailSessions(sessions, 6) {
		rpe := "未记录"
		if s.RPE > 0 {
			rpe = fmt.Sprintf("%.1f", s.RPE)
		}
		fmt.Fprintf(&b, "- %s：%s kg，%d 次 × %d 组，RPE %s\n", s.Date, fmtNum(s.WeightKg), s.Reps, s.Sets, rpe)
	}
	fmt.Fprintf(&b, "程序给出的下次安排：%s kg，%d 组 × %d 次，类型 %s；理由：%s。\n",
		fmtNum(next.WeightKg), next.Sets, next.Reps, next.Action, next.Reason)
	if len(hits) > 0 {
		b.WriteString("知识库参考资料：\n")
		for i, h := range hits {
			fmt.Fprintf(&b, "[%d] %s · %s：%s\n", i+1, h.Doc, h.Heading, h.Content)
		}
	}
	b.WriteString("请按系统要求写出两段建议。")
	return b.String()
}

// localAdviceText 没配大模型时的兜底文案，纯模板 + 规则结果，不联网。
func localAdviceText(ex model.Exercise, next coach.Next, nut coach.Nutrition, hits []coach.Hit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "下次怎么练：%s 建议 %s kg，%d 组 × %d 次。%s。\n", ex.Name, fmtNum(next.WeightKg), next.Sets, next.Reps, next.Reason)
	tip := "三餐规律，每餐都有一掌心大小的蛋白质，训练日主食可以多半个拳头。"
	switch nut.Goal {
	case "bulk":
		tip = "三餐吃饱的基础上，训练后加一餐（比如 300 ml 牛奶 + 1 根香蕉 + 2 个鸡蛋），把热量盈余稳稳补上。"
	case "cut":
		tip = "每餐先吃一份蛋白质和蔬菜，主食控制在一拳左右，训练后别再额外加餐。"
	}
	fmt.Fprintf(&b, "今天怎么吃：每日约 %.0f kcal，蛋白 %.0f g、碳水 %.0f g、脂肪 %.0f g。%s", nut.Calories, nut.ProteinG, nut.CarbsG, nut.FatG, tip)
	if len(hits) > 0 {
		fmt.Fprintf(&b, "\n依据《%s · %s》：%s", hits[0].Doc, hits[0].Heading, clip(hits[0].Content, 70))
	}
	return b.String()
}

var muscleLabel = map[string]string{
	"chest": "胸", "back": "背", "legs": "腿", "shoulders": "肩", "arms": "手臂", "core": "核心",
}

func (a *App) ask(c *gin.Context) {
	var req struct {
		Question string `json:"question"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "参数格式不对")
		return
	}
	q := strings.TrimSpace(req.Question)
	if n := utf8.RuneCountInString(q); n < 2 || n > 200 {
		fail(c, http.StatusBadRequest, "问题长度 2-200 个字")
		return
	}
	ctx := c.Request.Context()
	cits := a.rag.SearchRelevant(ctx, q, 3)

	var answer, source string
	if len(cits) == 0 {
		answer = coach.NoAnswerText()
		source = "local"
	} else if a.llm.Enabled() {
		text, err := a.llm.Chat(ctx, ragSystemPrompt, buildAskPrompt(q, cits))
		if err != nil {
			log.Printf("llm ask failed, fallback to local: %v", err)
			answer, source = localAnswer(cits), "local-fallback"
		} else {
			answer, source = text, a.llm.Label()
		}
	} else {
		answer, source = localAnswer(cits), "local"
	}
	ok(c, gin.H{"answer": answer, "citations": cits, "source": source})
}

func buildAskPrompt(q string, cits []coach.Hit) string {
	var b strings.Builder
	b.WriteString("资料：\n")
	for i, h := range cits {
		fmt.Fprintf(&b, "[%d] 《%s · %s》：%s\n", i+1, h.Doc, h.Heading, h.Content)
	}
	fmt.Fprintf(&b, "\n问题：%s", q)
	return b.String()
}

func localAnswer(cits []coach.Hit) string {
	var b strings.Builder
	b.WriteString("根据知识库：")
	for i, h := range cits {
		if i >= 2 {
			break
		}
		fmt.Fprintf(&b, "\n%d. 《%s · %s》%s", i+1, h.Doc, h.Heading, clip(h.Content, 110))
	}
	return b.String()
}

func tailSessions(s []coach.Session, n int) []coach.Session {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func fmtNum(v float64) string {
	return strconv.FormatFloat(round1(v), 'f', -1, 64)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
