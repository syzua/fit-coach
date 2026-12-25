package coach

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed evalset.json
var evalFS embed.FS

// EvalItem 评测集的一条样本：
//   - 正样本：问题 + 可接受的知识库文档（docs 里任意一个命中即算对）
//   - 负样本：知识库里没有答案的问题，正确行为是拒答（检索不到或最高分低于阈值）
type EvalItem struct {
	Question string   `json:"question"`
	Docs     []string `json:"docs,omitempty"`
	Negative bool     `json:"negative,omitempty"`
}

type EvalSet struct {
	Items []EvalItem `json:"items"`
}

func LoadEvalSet() (EvalSet, error) {
	var set EvalSet
	raw, err := evalFS.ReadFile("evalset.json")
	if err != nil {
		return set, err
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return set, err
	}
	return set, nil
}

// EvalMiss 一条没答对的样本，用来人工看检索错在哪。
type EvalMiss struct {
	Question string  `json:"question"`
	Expected string  `json:"expected"`
	Got      string  `json:"got"`
	Score    float64 `json:"score"`
	Negative bool    `json:"negative,omitempty"`
}

// EvalReport 一组检索配置在评测集上的结果。
type EvalReport struct {
	Mode        string
	Positives   int
	Negatives   int
	Recall1     float64 // top1 命中率（正样本）
	Recall3     float64 // top3 命中率（正样本）
	MRR         float64 // 平均倒数排名（正样本，截断到 3）
	RefusalRate float64 // 负样本拒答率
	FalseAccept int     // 负样本被误答的条数
	PosTop1     float64 // 正样本 top1 平均分
	NegTop1     float64 // 负样本 top1 平均分
	Misses      []EvalMiss
}

// Evaluate 在评测集上跑一遍检索（只评检索，不调用大模型）。
func Evaluate(r *Retriever, set EvalSet) EvalReport {
	rep := EvalReport{Positives: 0, Negatives: 0, Misses: []EvalMiss{}}
	var hit1, hit3, refused int
	var rr float64
	var posScores, negScores []float64
	ctx := context.Background()

	for _, it := range set.Items {
		// 和线上同口径：走 SearchRelevant（含拒答门控），没结果就等于拒答
		hits := r.SearchRelevant(ctx, it.Question, 3)
		top := 0.0
		if len(hits) > 0 {
			top = hits[0].Score
		}
		if it.Negative {
			rep.Negatives++
			negScores = append(negScores, top)
			if len(hits) == 0 {
				refused++
			} else {
				rep.FalseAccept++
				rep.Misses = append(rep.Misses, EvalMiss{
					Question: it.Question, Expected: "拒答", Got: hits[0].Doc + " · " + hits[0].Heading, Score: top, Negative: true,
				})
			}
			continue
		}

		rep.Positives++
		posScores = append(posScores, top)
		rank := 0
		for i, h := range hits {
			if evalDocMatched(it.Docs, h.Doc) {
				rank = i + 1
				break
			}
		}
		switch rank {
		case 1:
			hit1++
			hit3++
			rr += 1
		case 2:
			hit3++
			rr += 0.5
		case 3:
			hit3++
			rr += 1.0 / 3.0
		default:
			got := make([]string, 0, len(hits))
			for _, h := range hits {
				got = append(got, h.Doc+" · "+h.Heading)
			}
			gotText := strings.Join(got, "；")
			if gotText == "" {
				gotText = "（没过门控，拒答）"
			}
			rep.Misses = append(rep.Misses, EvalMiss{Question: it.Question, Expected: strings.Join(it.Docs, " / "), Got: gotText, Score: top})
		}
	}
	if rep.Positives > 0 {
		rep.Recall1 = float64(hit1) / float64(rep.Positives)
		rep.Recall3 = float64(hit3) / float64(rep.Positives)
		rep.MRR = rr / float64(rep.Positives)
	}
	if rep.Negatives > 0 {
		rep.RefusalRate = float64(refused) / float64(rep.Negatives)
	}
	rep.PosTop1 = avg(posScores)
	rep.NegTop1 = avg(negScores)
	sort.SliceStable(rep.Misses, func(i, j int) bool { return rep.Misses[i].Question < rep.Misses[j].Question })
	return rep
}

func evalDocMatched(docs []string, got string) bool {
	for _, d := range docs {
		if strings.Contains(got, d) {
			return true
		}
	}
	return false
}

func avg(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

// FormatEvalReport 输出 markdown 表格行 + 未命中列表，CLI 与 README 用同一份输出。
func FormatEvalReport(rep EvalReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "| %s | %.1f%% | %.1f%% | %.3f | %.1f%% | %d/%d | %.3f | %.3f |\n",
		rep.Mode, rep.Recall1*100, rep.Recall3*100, rep.MRR, rep.RefusalRate*100,
		rep.FalseAccept, rep.Negatives, rep.PosTop1, rep.NegTop1)
	return b.String()
}
