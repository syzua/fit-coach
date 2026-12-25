package store

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"fitcoach/internal/config"
	"fitcoach/internal/model"
)

// Open 根据配置打开数据库：生产用 MySQL，本地零依赖用 SQLite（同一套 GORM 模型）。
func Open(cfg config.Config) (*gorm.DB, error) {
	gcfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}

	var dial gorm.Dialector
	switch cfg.DBDriver {
	case "mysql":
		dial = mysql.Open(cfg.DSN)
	case "sqlite":
		if err := os.MkdirAll(filepath.Dir(cfg.SQLitePath), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite dir: %w", err)
		}
		dial = sqlite.Open(cfg.SQLitePath + "?_pragma=busy_timeout(5000)")
	default:
		return nil, fmt.Errorf("unsupported DB_DRIVER %q (mysql|sqlite)", cfg.DBDriver)
	}

	db, err := gorm.Open(dial, gcfg)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", cfg.DBDriver, err)
	}
	if err := db.AutoMigrate(&model.User{}, &model.Profile{}, &model.Exercise{}, &model.TrainingLog{}, &model.KBChunk{}, &model.Advice{}, &model.AgentRun{}, &model.BodyMetric{}, &model.Session{}, &model.SessionMessage{}); err != nil {
		return nil, fmt.Errorf("automigrate: %w", err)
	}
	return db, nil
}

// SeedExercises 首次启动时灌入预置动作库；已存在则跳过。
func SeedExercises(db *gorm.DB) error {
	var cnt int64
	if err := db.Model(&model.Exercise{}).Count(&cnt).Error; err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	rows := []model.Exercise{
		{Name: "杠铃卧推", Muscle: "chest", IsCompound: true},
		{Name: "哑铃卧推", Muscle: "chest", IsCompound: true},
		{Name: "上斜哑铃卧推", Muscle: "chest", IsCompound: true},
		{Name: "器械夹胸", Muscle: "chest"},
		{Name: "双杠臂屈伸", Muscle: "chest", IsCompound: true},
		{Name: "硬拉", Muscle: "back", IsCompound: true},
		{Name: "引体向上", Muscle: "back", IsCompound: true},
		{Name: "杠铃划船", Muscle: "back", IsCompound: true},
		{Name: "高位下拉", Muscle: "back"},
		{Name: "坐姿划船", Muscle: "back"},
		{Name: "杠铃深蹲", Muscle: "legs", IsCompound: true},
		{Name: "腿举", Muscle: "legs", IsCompound: true},
		{Name: "罗马尼亚硬拉", Muscle: "legs", IsCompound: true},
		{Name: "保加利亚分腿蹲", Muscle: "legs"},
		{Name: "腿弯举", Muscle: "legs"},
		{Name: "站姿提踵", Muscle: "legs"},
		{Name: "站姿杠铃推举", Muscle: "shoulders", IsCompound: true},
		{Name: "哑铃侧平举", Muscle: "shoulders"},
		{Name: "面拉", Muscle: "shoulders"},
		{Name: "杠铃弯举", Muscle: "arms"},
		{Name: "绳索下压", Muscle: "arms"},
		{Name: "平板支撑", Muscle: "core"},
		{Name: "悬垂举腿", Muscle: "core"},
	}
	return db.Create(&rows).Error
}
