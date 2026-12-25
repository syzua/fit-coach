// 评测命令：对比不同检索权重在同一份评测集上的表现。
//
//	go run ./cmd/eval              # 打印 markdown 表格 + 未命中明细
//	go run ./cmd/eval -v           # 额外打印各配置的未命中样本
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"fitcoach/internal/coach"
)

func main() {
	verbose := flag.Bool("v", false, "打印每个配置的未命中样本")
	jsonOut := flag.String("json", "", "把结果另存为 JSON 文件")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	emb := coach.NewLocalEmbedder()
	chunks, err := coach.ChunkDocs(ctx, emb)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chunk docs:", err)
		os.Exit(1)
	}
	set, err := coach.LoadEvalSet()
	if err != nil {
		fmt.Fprintln(os.Stderr, "load eval set:", err)
		os.Exit(1)
	}

	modes := []struct {
		name string
		vec  float64
		kw   float64
	}{
		{"纯向量 (1.0 / 0.0)", 1.0, 0.0},
		{"纯关键词 (0.0 / 1.0)", 0.0, 1.0},
		{"混合 (0.7 / 0.3)", 0.7, 0.3},
		{"混合 (0.6 / 0.4) ← 默认", 0.6, 0.4},
		{"混合 (0.5 / 0.5)", 0.5, 0.5},
	}

	fmt.Printf("知识库切片 %d 个 · 评测集 %d 条（正样本 %d / 负样本 %d）· 默认配置：0.6 向量 + 0.4 关键词 · 拒答门控：关键词覆盖 >= %.2f 或 余弦 >= %.2f · 向量 %s\n\n",
		len(chunks), len(set.Items), countPos(set), countNeg(set), coach.KeywordGate, coach.VectorGate, emb.Label())
	fmt.Println("| 检索配置 | Recall@1 | Recall@3 | MRR@3 | 负样本拒答率 | 误答 | 正样本 top1 均分 | 负样本 top1 均分 |")
	fmt.Println("| --- | --- | --- | --- | --- | --- | --- | --- |")

	reports := make([]coach.EvalReport, 0, len(modes))
	for _, m := range modes {
		r := coach.NewRetrieverWithWeights(chunks, emb, m.vec, m.kw)
		rep := coach.Evaluate(r, set)
		rep.Mode = m.name
		reports = append(reports, rep)
		fmt.Print(coach.FormatEvalReport(rep))
	}

	// 门控扫描：展示「拒答率 vs 正样本命中」的取舍，当前默认门控（0.22 / 0.35）就是从这里选的
	fmt.Println("\n拒答门控扫描（默认 0.6 / 0.4，只换门控阈值）：")
	fmt.Println("| 关键词门控 | 余弦门控 | Recall@1 | Recall@3 | 负样本拒答率 | 误答 |")
	fmt.Println("| --- | --- | --- | --- | --- | --- |")
	def := coach.NewRetriever(chunks, emb)
	gates := []struct {
		kw, vec float64
		note    string
	}{
		{0.001, 0.001, "关闭门控（只看融合分>0.04，相当于最早的行为）"},
		{0.15, 0.35, ""},
		{0.22, 0.35, "← 默认"},
		{0.30, 0.35, ""},
		{0.22, 0.25, ""},
		{0.22, 0.45, ""},
	}
	for _, g := range gates {
		rep := coach.Evaluate(def.WithGate(g.kw, g.vec), set)
		fmt.Printf("| %.2f | %.2f | %.1f%% | %.1f%% | %.1f%% | %d/%d | %s\n",
			g.kw, g.vec, rep.Recall1*100, rep.Recall3*100, rep.RefusalRate*100, rep.FalseAccept, rep.Negatives, g.note)
	}

	if *verbose {
		for _, rep := range reports {
			if len(rep.Misses) == 0 {
				continue
			}
			fmt.Printf("\n### %s 未命中 %d 条\n", rep.Mode, len(rep.Misses))
			for _, ms := range rep.Misses {
				kind := "正样本"
				if ms.Negative {
					kind = "负样本误答"
				}
				fmt.Printf("- [%s] %s\n    期望：%s\n    实际：%s（top1 分 %.3f）\n", kind, ms.Question, ms.Expected, ms.Got, ms.Score)
			}
		}
	}

	if *jsonOut != "" {
		b, _ := json.MarshalIndent(map[string]any{
			"chunks": len(chunks), "items": len(set.Items),
			"keyword_gate": coach.KeywordGate, "vector_gate": coach.VectorGate, "reports": reports,
		}, "", "  ")
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write json:", err)
			os.Exit(1)
		}
		fmt.Println("\nJSON ->", *jsonOut)
	}
}

func countPos(s coach.EvalSet) int {
	n := 0
	for _, it := range s.Items {
		if !it.Negative {
			n++
		}
	}
	return n
}

func countNeg(s coach.EvalSet) int {
	n := 0
	for _, it := range s.Items {
		if it.Negative {
			n++
		}
	}
	return n
}
