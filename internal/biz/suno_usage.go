package biz

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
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
	ID           string
	Title        string
	DurationSec  *int
	Status       string
	ErrorStage   string
	ErrorMessage string
}

// SunoUsageClipMedia holds fresh presigned playback/cover URLs and current
// pipeline status/error details for a clip inspected in admin usage logs.
type SunoUsageClipMedia struct {
	ClipID         string
	Title          string
	Status         string
	UpstreamStatus string
	MediaStatus    string
	ErrorStage     string
	ErrorMessage   string
	AudioURL       string
	CoverURL       string
	DurationSec    *int
}

// SunoUsageRequestParams holds sanitized generation parameters recorded on a
// usage log entry (never binary uploads or credentials).
type SunoUsageRequestParams struct {
	Title          string
	Description    string
	Style          string
	NegativeStyle  string
	Lyrics         string
	Instrumental   *bool
	VocalGender    string
	Weirdness      *float64
	StyleInfluence *float64
	AudioInfluence *float64
	Variety        *int
	Duration       *int
	VoiceID        string
	MaxMode        *bool
}

// SunoUsageLog is the domain object for one /v0/ gateway request trace.
type SunoUsageLog struct {
	ID             string
	TaskID         string
	At             time.Time
	KeyID          uuid.UUID
	KeyName        string
	Operation      string
	Model          string
	RequestedModel string
	Endpoint       string
	Status         string
	ErrorType      string
	ErrorMessage   string
	AccountID      *uuid.UUID
	AccountName    string
	Attempts       []SunoUsageAttempt
	Clips          []SunoUsageClip
	RequestParams  *SunoUsageRequestParams
	Credits        int
	DurationMs     int64
	ClientIP       string
	UserAgent      string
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
	Model        *string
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
	// SyncClipByRequestID atomically updates a single clip entry (and fills
	// model when empty, adjusting credits by creditDelta clamped at 0) on the
	// log row identified by requestID.
	SyncClipByRequestID(ctx context.Context, requestID string, clip SunoUsageClip, model string, creditDelta int) error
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
	clips    SunoClipRepo
	store    ObjectStore
	now      func() time.Time
}

// NewSunoUsageUsecase creates a SunoUsageUsecase.
func NewSunoUsageUsecase(
	logs SunoUsageLogRepo,
	accounts SunoAccountRepo,
	state SunoAccountStateRepo,
	keys SunoAPIKeyRepo,
	clips SunoClipRepo,
	store ObjectStore,
) *SunoUsageUsecase {
	return &SunoUsageUsecase{
		logs:     logs,
		accounts: accounts,
		state:    state,
		keys:     keys,
		clips:    clips,
		store:    store,
		now:      func() time.Time { return time.Now().UTC() },
	}
}

// GetClipMedia returns presigned playback/cover URLs and latest error details
// for a clip shown in usage logs (supports both /v0/ tracked clips and Live Test clips).
func (uc *SunoUsageUsecase) GetClipMedia(ctx context.Context, clipID string) (*SunoUsageClipMedia, error) {
	if _, err := Require(ctx, PermUsageRead); err != nil {
		return nil, err
	}
	clipID = strings.TrimSpace(clipID)
	if clipID == "" {
		return nil, kerrors.BadRequest("INVALID_ARGUMENT", "clip_id is required")
	}
	if strings.Contains(clipID, "/") || strings.Contains(clipID, "\\") || strings.Contains(clipID, "..") || strings.ContainsRune(clipID, '\x00') {
		return nil, kerrors.BadRequest("INVALID_ARGUMENT", "invalid clip_id")
	}

	if uc.clips != nil {
		clip, err := uc.clips.GetByClipID(ctx, clipID)
		if err == nil && clip != nil {
			out := &SunoUsageClipMedia{
				ClipID:         clip.ClipID,
				Title:          clip.Title,
				Status:         clip.ClientVisibleStatus(),
				UpstreamStatus: clip.UpstreamStatus,
				MediaStatus:    clip.MediaStatus,
				ErrorStage:     clip.ErrorStage,
				ErrorMessage:   clip.ErrorMessage,
			}
			if clip.Duration != nil && *clip.Duration > 0 {
				sec := int(*clip.Duration + 0.5)
				out.DurationSec = &sec
			}
			if uc.store != nil {
				if clip.AudioObjectKey != "" {
					if u, perr := uc.store.PresignGet(ctx, clip.AudioObjectKey, sunoPresignTTL, ""); perr == nil {
						out.AudioURL = u
					}
				}
				if clip.CoverObjectKey != "" {
					if u, perr := uc.store.PresignGet(ctx, clip.CoverObjectKey, sunoPresignTTL, ""); perr == nil {
						out.CoverURL = u
					}
				}
			}
			return out, nil
		}
		if err != nil && !errors.Is(err, ErrSunoClipNotFound) {
			return nil, err
		}
	}

	// Fallback for Live Test clips ingested directly to clips/test/<clipID>/audio.mp3.
	if uc.store != nil {
		testKey := "clips/test/" + clipID + "/audio.mp3"
		if _, err := uc.store.Stat(ctx, testKey); err == nil {
			if u, perr := uc.store.PresignGet(ctx, testKey, sunoPresignTTL, ""); perr == nil {
				return &SunoUsageClipMedia{
					ClipID:         clipID,
					Status:         ClipUpstreamComplete,
					UpstreamStatus: ClipUpstreamComplete,
					MediaStatus:    ClipMediaReady,
					AudioURL:       u,
				}, nil
			}
		}
	}

	return nil, kerrors.NotFound("CLIP_NOT_FOUND", "Clip media not found")
}

const maxUsageParamRunes = 4096

func truncateParamText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxUsageParamRunes {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxUsageParamRunes {
		return s
	}
	return string(runes[:maxUsageParamRunes]) + "…"
}

// extractUsageRequestParams parses lightweight generation parameters from a
// JSON request body for audit display. Non-JSON or empty bodies return nil.
func extractUsageRequestParams(body []byte) *SunoUsageRequestParams {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var raw struct {
		Title         string `json:"title"`
		Description   string `json:"description"`
		Style         string `json:"style"`
		NegativeStyle string `json:"negative_style"`
		Lyrics        string `json:"lyrics"`
		Prompt        string `json:"prompt"`
		Script        string `json:"script"`
		Instrumental  *bool  `json:"instrumental"`
		VocalGender   string `json:"vocal_gender"`
		Duration      *int   `json:"duration"`
		VoiceID       string `json:"voice_id"`
		MaxMode       *bool  `json:"max_mode"`
		Controls      *struct {
			Weirdness      *float64 `json:"weirdness"`
			StyleInfluence *float64 `json:"style_influence"`
			AudioInfluence *float64 `json:"audio_influence"`
			Variety        *int     `json:"variety"`
		} `json:"controls"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	desc := raw.Description
	if desc == "" {
		desc = raw.Prompt
	}
	lyrics := raw.Lyrics
	if lyrics == "" {
		lyrics = raw.Script
	}
	p := &SunoUsageRequestParams{
		Title:         truncateParamText(raw.Title),
		Description:   truncateParamText(desc),
		Style:         truncateParamText(raw.Style),
		NegativeStyle: truncateParamText(raw.NegativeStyle),
		Lyrics:        truncateParamText(lyrics),
		Instrumental:  raw.Instrumental,
		VocalGender:   strings.TrimSpace(raw.VocalGender),
		Duration:      raw.Duration,
		VoiceID:       strings.TrimSpace(raw.VoiceID),
		MaxMode:       raw.MaxMode,
	}
	if raw.Controls != nil {
		p.Weirdness = raw.Controls.Weirdness
		p.StyleInfluence = raw.Controls.StyleInfluence
		p.AudioInfluence = raw.Controls.AudioInfluence
		p.Variety = raw.Controls.Variety
	}
	if p.Title == "" && p.Description == "" && p.Style == "" && p.NegativeStyle == "" &&
		p.Lyrics == "" && p.Instrumental == nil && p.VocalGender == "" &&
		p.Weirdness == nil && p.StyleInfluence == nil && p.AudioInfluence == nil &&
		p.Variety == nil && p.Duration == nil && p.VoiceID == "" && p.MaxMode == nil {
		return nil
	}
	return p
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
	normRange, _, bucketDur, bucketCount := parseDashboardRange(rangeStr)

	// Build time buckets aligned to hour or UTC day. The summary covers the
	// same window as the trend, from the first bucket on, so that the two
	// add up: a window of exactly the range's length began part-way into a
	// bucket the trend does not show.
	endBucket := now.Truncate(bucketDur)
	startBucket := endBucket.Add(-time.Duration(bucketCount-1) * bucketDur)

	logs, err := uc.logs.ListSince(ctx, startBucket)
	if err != nil {
		return nil, err
	}
	accounts, err := uc.accounts.List(ctx)
	if err != nil {
		return nil, err
	}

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
		if entry.KeyID != uuid.Nil {
			activeKeys[entry.KeyID] = struct{}{}
		}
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
			switch entry.Status {
			case UsageStatusFailed:
				trend[idx].Failed++
			case UsageStatusSuccess:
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

		if entry.KeyID != uuid.Nil {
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
	activeIDs := make([]uuid.UUID, 0, len(accounts))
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
		activeIDs = append(activeIDs, a.ID)
	}
	if uc.state != nil && len(activeIDs) > 0 {
		if caches, cerr := uc.state.GetBillingCaches(ctx, activeIDs); cerr == nil {
			for _, id := range activeIDs {
				if cached := caches[id]; cached != nil && cached.Billing != nil && cached.Billing.Credits > 0 {
					pool.CreditsLeft += int64(cached.Billing.Credits)
				}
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
