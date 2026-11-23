package biz

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	UsageStatusSuccess = "success"
	UsageStatusFailed  = "failed"
	UsageStatusRunning = "running"

	UsageErrRateLimited      = "rate_limited"
	UsageErrCaptcha          = "captcha"
	UsageErrOutOfCredits     = "out_of_credits"
	UsageErrAuthFailed       = "auth_failed"
	UsageErrUpstreamError    = "upstream_error"
	UsageErrNetwork          = "network"
	UsageErrBadRequest       = "bad_request"
	UsageErrContentRejected  = "content_rejected"
	UsageErrGenerationFailed = "generation_failed"
	UsageErrKeyQuota         = "key_quota"
	UsageErrNoAccount        = "no_account"
)

// SunoUsageAttempt records one upstream account try during a gateway call.
type SunoUsageAttempt struct {
	N           int
	AccountID   string
	AccountName string
	Outcome     string
	HTTPStatus  *int
	DurationMs  int64
	Error       string
}

// SunoUsageClip summarizes one clip returned by a generation/read call.
type SunoUsageClip struct {
	ID          string
	Title       string
	DurationSec *int
	Status      string
}

// SunoUsageLog is the domain object for one /v0/ gateway request trace.
type SunoUsageLog struct {
	ID           string
	TaskID       string
	At           time.Time
	KeyID        uuid.UUID
	KeyName      string
	Operation    string
	Model        string
	Endpoint     string
	Status       string
	ErrorType    string
	ErrorMessage string
	AccountID    *uuid.UUID
	AccountName  string
	Attempts     []SunoUsageAttempt
	Clips        []SunoUsageClip
	Credits      int
	DurationMs   int64
	ClientIP     string
	UserAgent    string
}

// SunoUsageFilter filters ListSunoUsageLogs queries.
type SunoUsageFilter struct {
	Range        string
	Since        time.Time
	Query        string
	Status       string
	Operation    string
	Model        string
	KeyID        *uuid.UUID
	AccountID    *uuid.UUID
	FailoverOnly bool
	Limit        int
	Offset       int
}

// SunoUsageFacetRef is a key or account option for filter dropdowns.
type SunoUsageFacetRef struct {
	ID   string
	Name string
}

// SunoUsageFacets lists available filter values.
type SunoUsageFacets struct {
	Models   []string
	Keys     []SunoUsageFacetRef
	Accounts []SunoUsageFacetRef
}

// SunoDashboardSummary holds headline counters for the overview page.
type SunoDashboardSummary struct {
	Tasks       int64
	Failed      int64
	Songs       int64
	SongSeconds int64
	Credits     int64
	P50Seconds  int64
	ActiveKeys  int64
}

// SunoTrendPoint is one time bucket on the dashboard chart.
type SunoTrendPoint struct {
	TS        time.Time
	Succeeded int64
	Failed    int64
	Credits   int64
}

// SunoModelUsage aggregates usage by model name.
type SunoModelUsage struct {
	Model   string
	Tasks   int64
	Failed  int64
	Songs   int64
	Credits int64
}

// SunoOperationUsage aggregates usage by Suno operation.
type SunoOperationUsage struct {
	Operation string
	Tasks     int64
	Failed    int64
}

// SunoAccountPoolStats summarizes the upstream Suno account pool.
type SunoAccountPoolStats struct {
	Total       int64
	Active      int64
	CoolingDown int64
	Unavailable int64
	CreditsLeft int64
}

// SunoClientKeyUsage summarizes one client API key's activity in a range.
type SunoClientKeyUsage struct {
	ID      string
	Name    string
	Tasks   int64
	Failed  int64
	Songs   int64
	Credits int64
}

// SunoClientKeyOthers summarizes the tail keys outside the top-N ranking.
type SunoClientKeyOthers struct {
	Count   int64
	Tasks   int64
	Failed  int64
	Songs   int64
	Credits int64
}

// SunoKeyRanking holds the top keys and optional remainder bucket.
type SunoKeyRanking struct {
	Top    []SunoClientKeyUsage
	Others *SunoClientKeyOthers
}

// SunoDashboardStats is the complete overview response.
type SunoDashboardStats struct {
	Range      string
	Summary    SunoDashboardSummary
	Trend      []SunoTrendPoint
	Models     []SunoModelUsage
	Operations []SunoOperationUsage
	Pool       SunoAccountPoolStats
	Keys       SunoKeyRanking
}

// SunoUsageLogUpdate updates an existing request log row (e.g. as async
// suno:submit_clip / suno:poll_clip / SSE test stages complete).
type SunoUsageLogUpdate struct {
	TaskID       *string
	Status       *string
	ErrorType    *string
	ErrorMessage *string
	AccountID    *uuid.UUID
	AccountName  *string
	Attempts     []SunoUsageAttempt
	HasAttempts  bool
	Clips        []SunoUsageClip
	HasClips     bool
	Credits      *int
	DurationMs   *int64
}

// SunoUsageLogRepo persists and queries gateway request logs.
type SunoUsageLogRepo interface {
	Create(ctx context.Context, entry *SunoUsageLog) error
	GetByRequestID(ctx context.Context, requestID string) (*SunoUsageLog, error)
	UpdateByRequestID(ctx context.Context, requestID string, upd SunoUsageLogUpdate) error
	List(ctx context.Context, filter SunoUsageFilter) ([]*SunoUsageLog, int64, error)
	ListSince(ctx context.Context, since time.Time) ([]*SunoUsageLog, error)
	DistinctModels(ctx context.Context) ([]string, error)
}

// SunoUsageUsecase serves usage logs and dashboard statistics for admins.
type SunoUsageUsecase struct {
	logs     SunoUsageLogRepo
	accounts SunoAccountRepo
	state    SunoAccountStateRepo
	keys     SunoAPIKeyRepo
	now      func() time.Time
}

// NewSunoUsageUsecase creates a SunoUsageUsecase.
func NewSunoUsageUsecase(logs SunoUsageLogRepo, accounts SunoAccountRepo, state SunoAccountStateRepo, keys SunoAPIKeyRepo) *SunoUsageUsecase {
	return &SunoUsageUsecase{
		logs:     logs,
		accounts: accounts,
		state:    state,
		keys:     keys,
		now:      func() time.Time { return time.Now().UTC() },
	}
}

// ListLogs returns filtered gateway request logs.
func (uc *SunoUsageUsecase) ListLogs(ctx context.Context, filter SunoUsageFilter) ([]*SunoUsageLog, int64, error) {
	if _, err := Require(ctx, PermUsageRead); err != nil {
		return nil, 0, err
	}
	now := uc.now()
	if filter.Since.IsZero() {
		filter.Since = now.Add(-parseUsageRange(filter.Range, 24*time.Hour))
	}
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Limit > 200 {
		filter.Limit = 200
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return uc.logs.List(ctx, filter)
}

// GetFacets returns distinct models, keys, and accounts for filter dropdowns.
func (uc *SunoUsageUsecase) GetFacets(ctx context.Context) (*SunoUsageFacets, error) {
	if _, err := Require(ctx, PermUsageRead); err != nil {
		return nil, err
	}
	models, err := uc.logs.DistinctModels(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := uc.keys.List(ctx)
	if err != nil {
		return nil, err
	}
	accounts, err := uc.accounts.List(ctx)
	if err != nil {
		return nil, err
	}
	keyRefs := make([]SunoUsageFacetRef, 0, len(keys))
	for _, k := range keys {
		keyRefs = append(keyRefs, SunoUsageFacetRef{ID: k.ID.String(), Name: k.Name})
	}
	accRefs := make([]SunoUsageFacetRef, 0, len(accounts))
	for _, a := range accounts {
		accRefs = append(accRefs, SunoUsageFacetRef{ID: a.ID.String(), Name: a.Name})
	}
	return &SunoUsageFacets{
		Models:   models,
		Keys:     keyRefs,
		Accounts: accRefs,
	}, nil
}

// GetDashboard aggregates metrics across logs and the live account pool.
func (uc *SunoUsageUsecase) GetDashboard(ctx context.Context, rangeStr string) (*SunoDashboardStats, error) {
	if _, err := Require(ctx, PermUsageRead); err != nil {
		return nil, err
	}
	now := uc.now()
	normRange, dur, bucketDur, bucketCount := parseDashboardRange(rangeStr)
	since := now.Add(-dur)

	logs, err := uc.logs.ListSince(ctx, since)
	if err != nil {
		return nil, err
	}
	accounts, err := uc.accounts.List(ctx)
	if err != nil {
		return nil, err
	}

	// Build time buckets aligned to hour or UTC day.
	endBucket := now.Truncate(bucketDur)
	startBucket := endBucket.Add(-time.Duration(bucketCount-1) * bucketDur)
	trend := make([]SunoTrendPoint, bucketCount)
	for i := range trend {
		trend[i].TS = startBucket.Add(time.Duration(i) * bucketDur)
	}

	var summary SunoDashboardSummary
	activeKeys := make(map[uuid.UUID]struct{})
	durations := make([]int64, 0, len(logs))
	modelMap := make(map[string]*SunoModelUsage)
	opMap := make(map[string]*SunoOperationUsage)
	keyMap := make(map[uuid.UUID]*SunoClientKeyUsage)

	for _, entry := range logs {
		summary.Tasks++
		isFailed := entry.Status == UsageStatusFailed
		if isFailed {
			summary.Failed++
		}
		activeKeys[entry.KeyID] = struct{}{}
		summary.Credits += int64(entry.Credits)

		songCount := int64(len(entry.Clips))
		summary.Songs += songCount
		for _, c := range entry.Clips {
			if c.DurationSec != nil && *c.DurationSec > 0 {
				summary.SongSeconds += int64(*c.DurationSec)
			}
		}
		if entry.DurationMs > 0 {
			durations = append(durations, entry.DurationMs)
		}

		// Bucket index.
		bTS := entry.At.UTC().Truncate(bucketDur)
		idx := int(bTS.Sub(startBucket) / bucketDur)
		if idx >= 0 && idx < len(trend) {
			if isFailed {
				trend[idx].Failed++
			} else {
				trend[idx].Succeeded++
			}
			trend[idx].Credits += int64(entry.Credits)
		}

		if entry.Model != "" {
			m := modelMap[entry.Model]
			if m == nil {
				m = &SunoModelUsage{Model: entry.Model}
				modelMap[entry.Model] = m
			}
			m.Tasks++
			if isFailed {
				m.Failed++
			}
			m.Songs += songCount
			m.Credits += int64(entry.Credits)
		}

		if entry.Operation != "" {
			o := opMap[entry.Operation]
			if o == nil {
				o = &SunoOperationUsage{Operation: entry.Operation}
				opMap[entry.Operation] = o
			}
			o.Tasks++
			if isFailed {
				o.Failed++
			}
		}

		ku := keyMap[entry.KeyID]
		if ku == nil {
			ku = &SunoClientKeyUsage{ID: entry.KeyID.String(), Name: entry.KeyName}
			keyMap[entry.KeyID] = ku
		}
		ku.Tasks++
		if isFailed {
			ku.Failed++
		}
		ku.Songs += songCount
		ku.Credits += int64(entry.Credits)
	}

	summary.ActiveKeys = int64(len(activeKeys))
	if len(durations) > 0 {
		slices.Sort(durations)
		summary.P50Seconds = durations[len(durations)/2] / 1000
	}

	models := make([]SunoModelUsage, 0, len(modelMap))
	for _, m := range modelMap {
		models = append(models, *m)
	}
	slices.SortFunc(models, func(a, b SunoModelUsage) int {
		if a.Tasks != b.Tasks {
			return int(b.Tasks - a.Tasks)
		}
		return strings.Compare(a.Model, b.Model)
	})

	ops := make([]SunoOperationUsage, 0, len(opMap))
	for _, o := range opMap {
		ops = append(ops, *o)
	}
	slices.SortFunc(ops, func(a, b SunoOperationUsage) int {
		if a.Tasks != b.Tasks {
			return int(b.Tasks - a.Tasks)
		}
		return strings.Compare(a.Operation, b.Operation)
	})

	allKeys := make([]SunoClientKeyUsage, 0, len(keyMap))
	for _, ku := range keyMap {
		allKeys = append(allKeys, *ku)
	}
	slices.SortFunc(allKeys, func(a, b SunoClientKeyUsage) int {
		if a.Tasks != b.Tasks {
			return int(b.Tasks - a.Tasks)
		}
		return strings.Compare(a.Name, b.Name)
	})
	const topN = 8
	var ranking SunoKeyRanking
	if len(allKeys) <= topN {
		ranking.Top = allKeys
	} else {
		ranking.Top = allKeys[:topN]
		others := &SunoClientKeyOthers{Count: int64(len(allKeys) - topN)}
		for _, k := range allKeys[topN:] {
			others.Tasks += k.Tasks
			others.Failed += k.Failed
			others.Songs += k.Songs
			others.Credits += k.Credits
		}
		ranking.Others = others
	}

	var pool SunoAccountPoolStats
	for _, a := range accounts {
		pool.Total++
		if a.Status != SunoAccountStatusActive {
			pool.Unavailable++
			continue
		}
		if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
			pool.CoolingDown++
			continue
		}
		pool.Active++
		if uc.state != nil {
			if cached, cerr := uc.state.GetBillingCache(ctx, a.ID); cerr == nil && cached != nil && cached.Billing != nil && cached.Billing.Credits > 0 {
				pool.CreditsLeft += int64(cached.Billing.Credits)
			}
		}
	}

	return &SunoDashboardStats{
		Range:      normRange,
		Summary:    summary,
		Trend:      trend,
		Models:     models,
		Operations: ops,
		Pool:       pool,
		Keys:       ranking,
	}, nil
}

func parseUsageRange(r string, fallback time.Duration) time.Duration {
	switch strings.TrimSpace(r) {
	case "1h":
		return time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	case "30d":
		return 30 * 24 * time.Hour
	default:
		return fallback
	}
}

func parseDashboardRange(r string) (norm string, dur, bucket time.Duration, count int) {
	switch strings.TrimSpace(r) {
	case "7d":
		return "7d", 7 * 24 * time.Hour, 24 * time.Hour, 7
	case "30d":
		return "30d", 30 * 24 * time.Hour, 24 * time.Hour, 30
	default:
		return "24h", 24 * time.Hour, time.Hour, 24
	}
}
