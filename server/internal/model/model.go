package model

import "time"

type User struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	Nickname     string    `gorm:"size:32;uniqueIndex;not null" json:"nickname"`
	PasswordHash string    `gorm:"size:100;not null" json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

// Profile 身体档案：算 BMR / TDEE / 蛋白质全靠这几个字段，也是 AI 教练的输入。
type Profile struct {
	UserID        uint      `gorm:"primaryKey" json:"user_id"`
	Sex           string    `gorm:"size:8" json:"sex"` // male | female
	Age           int       `json:"age"`
	HeightCm      float64   `json:"height_cm"`
	WeightKg      float64   `json:"weight_kg"`
	Goal          string    `gorm:"size:16" json:"goal"`           // cut | maintain | bulk
	ActivityLevel string    `gorm:"size:16" json:"activity_level"` // sedentary | light | moderate | high
	UpdatedAt     time.Time `json:"updated_at"`
}

// Exercise 预置动作库。
type Exercise struct {
	ID         uint   `gorm:"primaryKey" json:"id"`
	Name       string `gorm:"size:32;uniqueIndex;not null" json:"name"`
	Muscle     string `gorm:"size:16;index;not null" json:"muscle"` // chest|back|legs|shoulders|arms|core
	IsCompound bool   `json:"is_compound"`
}

// TrainingLog 一次动作记录：某个动作在某天做了 sets 组 × reps 次，重量 weight_kg。
type TrainingLog struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	UserID     uint      `gorm:"index;not null" json:"user_id"`
	ExerciseID uint      `gorm:"index;not null" json:"exercise_id"`
	Date       string    `gorm:"size:10;index;not null" json:"date"` // YYYY-MM-DD
	WeightKg   float64   `json:"weight_kg"`
	Reps       int       `gorm:"not null" json:"reps"`
	Sets       int       `gorm:"not null" json:"sets"`
	RPE        float64   `json:"rpe"` // 自觉用力程度 6-10，0 表示没记录
	Note       string    `gorm:"size:100" json:"note"`
	CreatedAt  time.Time `json:"created_at"`
}

// BodyMetric 一条身体数据快照：体重必填，腰/胸/臀围可选。用于画趋势曲线。
type BodyMetric struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index;not null" json:"user_id"`
	Date      string    `gorm:"size:10;index;not null" json:"date"` // YYYY-MM-DD，同一天覆盖写
	WeightKg  float64   `json:"weight_kg"`
	WaistCm   float64   `json:"waist_cm"` // 0 表示没记
	ChestCm   float64   `json:"chest_cm"`
	HipCm     float64   `json:"hip_cm"`
	CreatedAt time.Time `json:"created_at"`
}

// KBChunk 健身知识库切片 + 向量（JSON 数组文本，MySQL / SQLite 通用）。
type KBChunk struct {
	ID      uint   `gorm:"primaryKey"`
	Doc     string `gorm:"size:80;not null"`
	Heading string `gorm:"size:120"`
	Content string `gorm:"type:text;not null"`
	Vector  string `gorm:"type:text;not null"`
	Dim     int
}

// Advice 每次 AI 教练建议的结果快照，首页展示最近一条。
type Advice struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	UserID     uint      `gorm:"index;not null" json:"user_id"`
	ExerciseID uint      `json:"exercise_id"`
	Payload    string    `gorm:"type:text;not null" json:"-"`
	Source     string    `gorm:"size:48" json:"source"`
	CreatedAt  time.Time `json:"created_at"`
}

// Session 一次多轮教练会话：前端刷新后靠它找回上下文，让追问能跨页面/跨设备接续。
type Session struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index;not null" json:"user_id"`
	Title     string    `gorm:"size:64" json:"title"` // 用第一条消息前若干字作标题
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SessionMessage 会话里的一条消息：user 提问 / assistant 回答，以及这轮调用的工具与引用（JSON 文本）。
type SessionMessage struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	SessionID uint      `gorm:"index;not null" json:"session_id"`
	Role      string    `gorm:"size:16;not null" json:"role"` // user | assistant
	Content   string    `gorm:"type:text;not null" json:"content"`
	Steps     string    `gorm:"type:text" json:"steps"`     // JSON 数组（工具调用留痕）
	Citations string    `gorm:"type:text" json:"citations"` // JSON 数组（知识库引用）
	CreatedAt time.Time `json:"created_at"`
}

// AgentRun 每次智能体对话的留痕：问题、答案、调用过的工具、耗时，用来回放和评估。
type AgentRun struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index;not null" json:"user_id"`
	Message   string    `gorm:"size:400;not null" json:"message"`
	Answer    string    `gorm:"type:text" json:"answer"`
	Steps     string    `gorm:"type:text" json:"-"` // JSON 数组
	Citations string    `gorm:"type:text" json:"-"` // JSON 数组
	Source    string    `gorm:"size:48" json:"source"`
	Rounds    int       `json:"rounds"`
	LatencyMS int64     `json:"latency_ms"`
	Tokens    int       `json:"tokens"` // 这次对话累计 token（模型多轮往返求和），本地模式为 0
	CreatedAt time.Time `json:"created_at"`
}
