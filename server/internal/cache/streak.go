package cache

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// StreakStore 记录每人打过卡的日期，并计算「截至今天」的连续打卡天数。
// 生产走 Redis（SADD + SISMEMBER），没配 Redis 时退回内存实现，接口完全一致。
type StreakStore interface {
	Mark(ctx context.Context, uid uint, date string) (streak int, err error)
	Get(ctx context.Context, uid uint, today string) (streak int, err error)
	Close() error
}

// ---- Redis ----

type redisStreak struct{ rdb *redis.Client }

func NewRedisStreak(addr, password string, db int) StreakStore {
	return &redisStreak{rdb: redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: db})}
}

func key(uid uint) string { return fmt.Sprintf("nest:checkin:%d", uid) }

func (s *redisStreak) Mark(ctx context.Context, uid uint, date string) (int, error) {
	if err := s.rdb.SAdd(ctx, key(uid), date).Err(); err != nil {
		return 0, err
	}
	return s.Get(ctx, uid, date)
}

func (s *redisStreak) Get(ctx context.Context, uid uint, today string) (int, error) {
	has := func(d string) bool {
		n, err := s.rdb.SIsMember(ctx, key(uid), d).Result()
		return err == nil && n
	}
	return streakFrom(has, today), nil
}

func (s *redisStreak) Close() error { return s.rdb.Close() }

// ---- Memory ----

type memStreak struct {
	mu   sync.Mutex
	days map[uint]map[string]struct{}
}

func NewMemStreak() StreakStore {
	return &memStreak{days: map[uint]map[string]struct{}{}}
}

func (s *memStreak) Mark(_ context.Context, uid uint, date string) (int, error) {
	s.mu.Lock()
	if s.days[uid] == nil {
		s.days[uid] = map[string]struct{}{}
	}
	s.days[uid][date] = struct{}{}
	s.mu.Unlock()
	return s.Get(context.Background(), uid, date)
}

func (s *memStreak) Get(_ context.Context, uid uint, today string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	has := func(d string) bool {
		_, ok := s.days[uid][d]
		return ok
	}
	return streakFrom(has, today), nil
}

func (s *memStreak) Close() error { return nil }

// streakFrom 从 today 往前数连续有打卡的天数；今天还没打卡则从昨天开始数（连续天数还没断）。
func streakFrom(has func(string) bool, today string) int {
	d, err := time.Parse("2006-01-02", today)
	if err != nil {
		return 0
	}
	if !has(today) {
		d = d.AddDate(0, 0, -1)
	}
	n := 0
	for i := 0; i < 3660 && has(d.Format("2006-01-02")); i++ {
		n++
		d = d.AddDate(0, 0, -1)
	}
	return n
}
