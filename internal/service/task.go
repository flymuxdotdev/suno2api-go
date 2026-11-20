package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/hibiken/asynq"
)

// TaskService handles background tasks: the transport adapter for the
// asynq worker, as the API services are for HTTP.
type TaskService struct {
	mail        *biz.MailUsecase
	maintenance *biz.MaintenanceUsecase
	proxies     *biz.SunoProxyUsecase
}

func NewTaskService(mail *biz.MailUsecase, maintenance *biz.MaintenanceUsecase, proxies *biz.SunoProxyUsecase) *TaskService {
	return &TaskService{mail: mail, maintenance: maintenance, proxies: proxies}
}

// Register adds every task handler to the worker's mux.
func (s *TaskService) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(biz.TaskSendEmail, s.sendEmail)
	mux.HandleFunc(biz.TaskPruneSessionIndexes, s.pruneSessionIndexes)
	mux.HandleFunc(biz.TaskSweepExpiredProxies, s.sweepExpiredProxies)
}

func (s *TaskService) sendEmail(ctx context.Context, t *asynq.Task) error {
	var e biz.Email
	if err := json.Unmarshal(t.Payload(), &e); err != nil {
		// A payload that cannot be read never will be: do not retry.
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	return s.mail.Send(ctx, &e)
}

func (s *TaskService) pruneSessionIndexes(ctx context.Context, _ *asynq.Task) error {
	n, err := s.maintenance.PruneSessionIndexes(ctx)
	if err != nil {
		return err
	}
	log.Info("pruned stale session index entries", "removed", n)
	return nil
}

func (s *TaskService) sweepExpiredProxies(ctx context.Context, _ *asynq.Task) error {
	n, err := s.proxies.SweepExpired(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		log.Info("swept expired outbound proxies", "expired", n)
	}
	return nil
}
