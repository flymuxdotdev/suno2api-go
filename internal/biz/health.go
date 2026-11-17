package biz

import (
	"context"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v3/log"
)

// healthTimeout bounds each dependency check, so a hung store answers
// "down" instead of hanging the probe.
const healthTimeout = 2 * time.Second

// HealthRepo checks the stores the service cannot work without.
type HealthRepo interface {
	PingDatabase(ctx context.Context) error
	PingRedis(ctx context.Context) error
}

// Health is the result of a check; OK only when every dependency is up.
type Health struct {
	Database bool
	Redis    bool
}

func (h Health) OK() bool { return h.Database && h.Redis }

// HealthUsecase answers the health probe.
type HealthUsecase struct {
	repo HealthRepo
}

func NewHealthUsecase(repo HealthRepo) *HealthUsecase {
	return &HealthUsecase{repo: repo}
}

// Check pings every dependency concurrently. Which one failed, and why,
// goes to the log only: the probe's answer may be reachable from outside.
func (uc *HealthUsecase) Check(ctx context.Context) Health {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	var dbErr, redisErr error
	var wg sync.WaitGroup
	wg.Go(func() { dbErr = uc.repo.PingDatabase(ctx) })
	wg.Go(func() { redisErr = uc.repo.PingRedis(ctx) })
	wg.Wait()
	if dbErr != nil {
		log.Error("health check: database unreachable", "err", dbErr)
	}
	if redisErr != nil {
		log.Error("health check: redis unreachable", "err", redisErr)
	}
	return Health{Database: dbErr == nil, Redis: redisErr == nil}
}
