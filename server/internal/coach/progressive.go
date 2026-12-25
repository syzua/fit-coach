package coach

import (
	"fmt"
	"math"
	"strconv"
)

// Session 某天某个动作的汇总（同一天多条记录取最重的一条）。
type Session struct {
	Date     string  `json:"date"`
	WeightKg float64 `json:"weight_kg"`
	Reps     int     `json:"reps"`
	Sets     int     `json:"sets"`
	RPE      float64 `json:"rpe,omitempty"`
}

// Next 下次训练的安排。数字由规则算出，模型只负责解释，不允许改数字。
type Next struct {
	WeightKg float64 `json:"weight_kg"`
	Sets     int     `json:"sets"`
	Reps     int     `json:"reps"`
	Action   string  `json:"action"` // up | hold | deload | start
	Reason   string  `json:"reason"`
}

// 双渐进：先在固定重量下把次数做到 8 次，再加重并把次数回落到 5 次重新往上爬。
const (
	targetReps = 8
	dropReps   = 5
)

// NextWeight 根据按日期升序排列的历史给出下一次的重量 / 次数 / 组数。
// inc 为建议加重幅度：上肢复合动作 2.5 kg，下肢 5 kg。
func NextWeight(sessions []Session, inc float64) Next {
	if len(sessions) == 0 {
		return Next{Action: "start", Reason: "这个动作还没有训练记录，先完成一次训练，教练再帮你排重量"}
	}
	last := sessions[len(sessions)-1]
	if inc <= 0 {
		inc = 2.5
	}
	n := Next{WeightKg: last.WeightKg, Sets: maxInt(last.Sets, 1), Reps: maxInt(last.Reps, 1)}

	// 1) 停滞判定：最近连续几次都在同一重量、次数没有超过上一次 → 减载 10%
	stall := 0
	for i := len(sessions) - 1; i > 0; i-- {
		cur, prev := sessions[i], sessions[i-1]
		if sameWeight(cur.WeightKg, prev.WeightKg) && cur.Reps <= prev.Reps {
			stall++
		} else {
			break
		}
	}
	if stall >= 2 {
		w := roundTo(last.WeightKg*0.9, 2.5)
		if w < 0 {
			w = 0
		}
		n.WeightKg = w
		n.Action = "deload"
		n.Reason = fmt.Sprintf("同一重量连续 %d 次没有进步，建议减载约 10%% 到 %s kg，把动作质量和状态找回来，再逐步加回去", stall, fmtKg(w))
		return n
	}

	// 2) 上一次接近力竭 → 保持重量再巩固一次
	if last.RPE >= 9.5 {
		n.Action = "hold"
		n.Reason = fmt.Sprintf("上次 RPE %.1f 已经接近力竭，先保持 %s kg 把同样的次数做稳，不急着加重", last.RPE, fmtKg(last.WeightKg))
		return n
	}

	// 3) 次数做到 8 次且还有余力 → 加重，次数回落到 5 次
	if last.Reps >= targetReps {
		n.WeightKg = roundTo(last.WeightKg+inc, 2.5)
		n.Action = "up"
		n.Reps = dropReps
		if last.Reps < dropReps {
			n.Reps = last.Reps
		}
		n.Reason = fmt.Sprintf("上次 %s kg 完成 %d 次 × %d 组，达到 %d 次目标且没有记录到力竭（RPE 8 左右），按渐进超负荷加重 %s kg；加重后次数先回落到 %d 次，再逐次加回 %d 次",
			fmtKg(last.WeightKg), last.Reps, last.Sets, targetReps, fmtKg(inc), n.Reps, targetReps)
		return n
	}

	// 4) 次数还不够 → 保持重量，下次多做 1 次
	n.Action = "hold"
	n.Reps = last.Reps + 1
	n.Reason = fmt.Sprintf("上次 %s kg 完成 %d 次，还没到 %d 次的目标，先不加重；下次用同样的重量争取做到 %d 次 × %d 组", fmtKg(last.WeightKg), last.Reps, targetReps, n.Reps, n.Sets)
	return n
}

func sameWeight(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func roundTo(v, step float64) float64 {
	if step <= 0 {
		return v
	}
	return math.Round(v/step) * step
}

func fmtKg(v float64) string {
	return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
