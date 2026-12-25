package coach

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fitcoach/internal/model"
)

func TestLocalEmbedderSimilarity(t *testing.T) {
	e := NewLocalEmbedder()
	vs, err := e.Embed(context.Background(), []string{
		"蛋白质每天吃多少",
		"减脂期蛋白质摄入量建议",
		"今天天气真不错适合出去散步",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := cosine(vs[0], vs[0]); math.Abs(got-1) > 1e-4 {
		t.Fatalf("self cosine = %v, want 1", got)
	}
	similar := cosine(vs[0], vs[1])
	dissimilar := cosine(vs[0], vs[2])
	if similar <= dissimilar {
		t.Fatalf("similar %v should be > dissimilar %v", similar, dissimilar)
	}
}

func TestRetrieverFindsRelevantDocs(t *testing.T) {
	emb := NewLocalEmbedder()
	chunks, err := ChunkDocs(context.Background(), emb)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 20 {
		t.Fatalf("expected >= 20 chunks, got %d", len(chunks))
	}
	r := NewRetriever(chunks, emb)

	cases := []struct {
		query string
		want  []string
	}{
		{"减脂期每天蛋白质吃多少", []string{"蛋白质摄入", "减脂饮食", "增肌热量与宏量营养素"}},
		{"深蹲重量上不去了怎么办", []string{"平台期与减载", "渐进超负荷", "训练重量与次数选择"}},
		{"训练后多久吃东西", []string{"训练前后饮食与补剂", "蛋白质摄入"}},
	}
	for _, tc := range cases {
		hits := r.Search(context.Background(), tc.query, 3)
		if len(hits) == 0 {
			t.Fatalf("query %q: no hits", tc.query)
		}
		ok := false
		for _, h := range hits {
			for _, w := range tc.want {
				if strings.Contains(h.Doc, w) {
					ok = true
				}
			}
		}
		if !ok {
			t.Fatalf("query %q: top hits %v not in expected %v", tc.query, hitDocs(hits), tc.want)
		}
		if hits[0].Score <= 0.08 {
			t.Fatalf("query %q: score too low %v", tc.query, hits[0].Score)
		}
	}

	// 与健身无关的问题不应该高分命中
	if hits := r.Search(context.Background(), "今天股市涨了吗", 3); len(hits) > 0 && hits[0].Score > 0.35 {
		t.Fatalf("unrelated query scored too high: %+v", hits[0])
	}
}

func hitDocs(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Doc + "/" + h.Heading
	}
	return out
}

func TestNextWeight(t *testing.T) {
	t.Run("空历史", func(t *testing.T) {
		n := NextWeight(nil, 2.5)
		if n.Action != "start" {
			t.Fatalf("action = %q", n.Action)
		}
	})
	t.Run("做到8次且有余力加重", func(t *testing.T) {
		n := NextWeight([]Session{
			{Date: "2026-12-18", WeightKg: 60, Reps: 5, Sets: 5, RPE: 8},
			{Date: "2026-12-22", WeightKg: 60, Reps: 8, Sets: 5, RPE: 8},
		}, 2.5)
		if n.Action != "up" || n.WeightKg != 62.5 || n.Reps != 5 || n.Sets != 5 {
			t.Fatalf("got %+v", n)
		}
	})
	t.Run("下肢加重5kg", func(t *testing.T) {
		n := NextWeight([]Session{{Date: "2026-12-22", WeightKg: 80, Reps: 8, Sets: 5, RPE: 8}}, 5)
		if n.Action != "up" || n.WeightKg != 85 {
			t.Fatalf("got %+v", n)
		}
	})
	t.Run("次数不够保持并加一次", func(t *testing.T) {
		n := NextWeight([]Session{{Date: "2026-12-22", WeightKg: 60, Reps: 6, Sets: 5, RPE: 8}}, 2.5)
		if n.Action != "hold" || n.WeightKg != 60 || n.Reps != 7 {
			t.Fatalf("got %+v", n)
		}
	})
	t.Run("RPE9.5保持不加", func(t *testing.T) {
		n := NextWeight([]Session{{Date: "2026-12-22", WeightKg: 60, Reps: 8, Sets: 5, RPE: 9.5}}, 2.5)
		if n.Action != "hold" || n.WeightKg != 60 || n.Reps != 8 {
			t.Fatalf("got %+v", n)
		}
	})
	t.Run("连续停滞减载10%", func(t *testing.T) {
		n := NextWeight([]Session{
			{Date: "2026-12-15", WeightKg: 60, Reps: 8, Sets: 5, RPE: 8},
			{Date: "2026-12-18", WeightKg: 60, Reps: 8, Sets: 5, RPE: 8},
			{Date: "2026-12-22", WeightKg: 60, Reps: 8, Sets: 5, RPE: 8},
		}, 2.5)
		if n.Action != "deload" || n.WeightKg != 55 {
			t.Fatalf("got %+v", n)
		}
	})
	t.Run("次数进步不算停滞", func(t *testing.T) {
		n := NextWeight([]Session{
			{Date: "2026-12-18", WeightKg: 60, Reps: 6, Sets: 5, RPE: 8},
			{Date: "2026-12-22", WeightKg: 60, Reps: 8, Sets: 5, RPE: 8},
		}, 2.5)
		if n.Action != "up" || n.WeightKg != 62.5 {
			t.Fatalf("got %+v", n)
		}
	})
}

func TestCalcNutrition(t *testing.T) {
	male := model.Profile{Sex: "male", Age: 25, HeightCm: 178, WeightKg: 75, Goal: "bulk", ActivityLevel: "moderate"}
	n := CalcNutrition(male)
	// BMR = 10*75 + 6.25*178 - 5*25 + 5 = 1742.5；TDEE = 1742.5*1.55 = 2700.875；+300 盈余
	assertNear(t, "bmr", n.BMR, 1743)
	assertNear(t, "tdee", n.TDEE, 2701)
	assertNear(t, "calories", n.Calories, 3001)
	assertNear(t, "protein", n.ProteinG, 135)
	assertNear(t, "fat", n.FatG, 75)
	if math.Abs(n.ProteinG*4+n.CarbsG*4+n.FatG*9-n.Calories) > 12 {
		t.Fatalf("macros do not add up: %+v", n)
	}

	female := model.Profile{Sex: "female", Age: 30, HeightCm: 165, WeightKg: 60, Goal: "cut", ActivityLevel: "light"}
	f := CalcNutrition(female)
	assertNear(t, "female bmr", f.BMR, 1320)
	assertNear(t, "female tdee", f.TDEE, 1815)
	assertNear(t, "female calories", f.Calories, 1415)
	assertNear(t, "female protein", f.ProteinG, 120)
	assertNear(t, "female fat", f.FatG, 48)

	if z := CalcNutrition(model.Profile{}); z.Calories != 0 {
		t.Fatalf("empty profile should give zero nutrition, got %+v", z)
	}
}

func assertNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1.5 {
		t.Fatalf("%s = %v, want ~%v", name, got, want)
	}
}

func TestLLMClientWithMockServer(t *testing.T) {
	var gotAuth, gotModel, gotPath string
	var gotMsgs int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		gotMsgs = len(body.Messages)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"  下次怎么练：保持 60 kg。  "}}]}`)
	}))
	defer srv.Close()

	l := NewLLM(srv.URL, "sk-test", "deepseek-chat")
	if !l.Enabled() || l.Label() != "deepseek-chat" {
		t.Fatalf("unexpected client state: enabled=%v label=%s", l.Enabled(), l.Label())
	}
	text, err := l.Chat(context.Background(), "sys", "user")
	if err != nil {
		t.Fatal(err)
	}
	if text != "下次怎么练：保持 60 kg。" {
		t.Fatalf("text = %q", text)
	}
	if gotPath != "/chat/completions" || gotAuth != "Bearer sk-test" || gotModel != "deepseek-chat" || gotMsgs != 2 {
		t.Fatalf("request mismatch: path=%s auth=%s model=%s msgs=%d", gotPath, gotAuth, gotModel, gotMsgs)
	}

	// 上游 500 应该返回错误而不是 panic
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	if _, err := NewLLM(bad.URL, "sk-test", "m").Chat(context.Background(), "s", "u"); err == nil {
		t.Fatal("expected error on non-2xx")
	}
	if NewLLM("", "", "").Enabled() {
		t.Fatal("empty key should be disabled")
	}
	if _, err := NewLLM("", "", "").Chat(context.Background(), "s", "u"); err == nil {
		t.Fatal("disabled client should return error")
	}
}

func TestRemoteEmbedderBatches(t *testing.T) {
	var batches []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" || r.Header.Get("Authorization") != "Bearer sk-emb" {
			t.Errorf("unexpected request %s auth=%s", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		batches = append(batches, len(body.Input))
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		resp := struct {
			Data []item `json:"data"`
		}{}
		for i := range body.Input {
			resp.Data = append(resp.Data, item{Index: i, Embedding: []float32{float32(i + 1), 1}})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	e := NewRemoteEmbedder(srv.URL, "sk-emb", "text-embedding-v3")
	texts := make([]string, 23)
	for i := range texts {
		texts[i] = "文本"
	}
	vecs, err := e.Embed(context.Background(), texts)
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 23 {
		t.Fatalf("len(vecs)=%d", len(vecs))
	}
	if len(batches) != 3 || batches[0] != 10 || batches[1] != 10 || batches[2] != 3 {
		t.Fatalf("batches = %v, want [10 10 3]", batches)
	}
	if vecs[0][0] != 1 || vecs[10][0] != 1 {
		t.Fatalf("vectors should be re-indexed per batch: %v %v", vecs[0], vecs[10])
	}
}
