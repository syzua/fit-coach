package coach

import (
	"fmt"
	"math"

	"fitcoach/internal/model"
)

// Nutrition 每日热量与三大营养素目标。用 Mifflin-St Jeor 公式自己算，不交给模型编数字。
type Nutrition struct {
	BMR      float64 `json:"bmr"`
	TDEE     float64 `json:"tdee"`
	Calories float64 `json:"calories"`
	ProteinG float64 `json:"protein_g"`
	CarbsG   float64 `json:"carbs_g"`
	FatG     float64 `json:"fat_g"`
	Goal     string  `json:"goal"`
}

var activityFactor = map[string]float64{
	"sedentary": 1.2,
	"light":     1.375,
	"moderate":  1.55,
	"high":      1.725,
}

// CalcNutrition 根据档案算每日目标。档案不全返回零值。
func CalcNutrition(p model.Profile) Nutrition {
	if p.HeightCm <= 0 || p.WeightKg <= 0 || p.Age <= 0 {
		return Nutrition{}
	}
	w, h, age := p.WeightKg, p.HeightCm, float64(p.Age)

	// Mifflin-St Jeor
	bmr := 10*w + 6.25*h - 5*age + 5
	if p.Sex == "female" {
		bmr = 10*w + 6.25*h - 5*age - 161
	}
	factor := activityFactor[p.ActivityLevel]
	if factor == 0 {
		factor = 1.375
	}
	tdee := bmr * factor

	var cal, proteinPerKg, fatPerKg float64
	switch p.Goal {
	case "cut":
		cal, proteinPerKg, fatPerKg = tdee-400, 2.0, 0.8
	case "bulk":
		cal, proteinPerKg, fatPerKg = tdee+300, 1.8, 1.0
	default:
		cal, proteinPerKg, fatPerKg = tdee, 1.6, 0.9
	}
	if cal < 1200 {
		cal = 1200
	}
	protein := w * proteinPerKg
	fat := w * fatPerKg
	carbs := (cal - protein*4 - fat*9) / 4
	if carbs < w { // 碳水不低于 1 g/kg，差的热量从脂肪里让
		carbs = w
		fat = (cal - protein*4 - carbs*4) / 9
		if fat < 0 {
			fat = 0
		}
	}
	return Nutrition{
		BMR:      math.Round(bmr),
		TDEE:     math.Round(tdee),
		Calories: math.Round(cal),
		ProteinG: math.Round(protein),
		CarbsG:   math.Round(carbs),
		FatG:     math.Round(fat),
		Goal:     p.Goal,
	}
}

func (n Nutrition) Summary() string {
	if n.Calories == 0 {
		return "未填写身体档案"
	}
	return fmt.Sprintf("每日 %.0f kcal（蛋白 %.0f g / 碳水 %.0f g / 脂肪 %.0f g，基础代谢 %.0f，维持 %.0f）",
		n.Calories, n.ProteinG, n.CarbsG, n.FatG, n.BMR, n.TDEE)
}
