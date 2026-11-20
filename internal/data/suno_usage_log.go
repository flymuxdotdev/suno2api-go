package data

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/schema"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunousagelog"
)

type sunoUsageLogRepo struct {
	data *Data
}

// NewSunoUsageLogRepo creates a Postgres-backed biz.SunoUsageLogRepo.
func NewSunoUsageLogRepo(d *Data) biz.SunoUsageLogRepo {
	return &sunoUsageLogRepo{data: d}
}

func (r *sunoUsageLogRepo) Create(ctx context.Context, entry *biz.SunoUsageLog) error {
	attempts := make([]schema.SunoUsageLogAttempt, 0, len(entry.Attempts))
	for _, a := range entry.Attempts {
		attempts = append(attempts, schema.SunoUsageLogAttempt{
			N:           a.N,
			AccountID:   a.AccountID,
			AccountName: a.AccountName,
			Outcome:     a.Outcome,
			HTTPStatus:  a.HTTPStatus,
			DurationMs:  a.DurationMs,
			Error:       a.Error,
		})
	}
	clips := make([]schema.SunoUsageLogClip, 0, len(entry.Clips))
	for _, c := range entry.Clips {
		clips = append(clips, schema.SunoUsageLogClip{
			ID:          c.ID,
			Title:       c.Title,
			DurationSec: c.DurationSec,
			Status:      c.Status,
		})
	}

	b := r.data.db.SunoUsageLog.Create().
		SetRequestID(entry.ID).
		SetAPIKeyID(entry.KeyID).
		SetAPIKeyName(entry.KeyName).
		SetOperation(entry.Operation).
		SetModel(entry.Model).
		SetEndpoint(entry.Endpoint).
		SetStatus(entry.Status).
		SetAttempts(attempts).
		SetClips(clips).
		SetCredits(entry.Credits).
		SetDurationMs(entry.DurationMs).
		SetClientIP(entry.ClientIP).
		SetUserAgent(entry.UserAgent)

	if entry.TaskID != "" {
		b.SetTaskID(entry.TaskID)
	}
	if entry.ErrorType != "" {
		b.SetErrorType(entry.ErrorType)
	}
	if entry.ErrorMessage != "" {
		b.SetErrorMessage(entry.ErrorMessage)
	}
	if entry.AccountID != nil {
		b.SetAccountID(*entry.AccountID)
	}
	if entry.AccountName != "" {
		b.SetAccountName(entry.AccountName)
	}
	if !entry.At.IsZero() {
		b.SetCreatedAt(entry.At)
	}
	return b.Exec(ctx)
}

func (r *sunoUsageLogRepo) List(ctx context.Context, filter biz.SunoUsageFilter) ([]*biz.SunoUsageLog, int64, error) {
	q := r.data.db.SunoUsageLog.Query()
	if !filter.Since.IsZero() {
		q = q.Where(sunousagelog.CreatedAtGTE(filter.Since))
	}
	if filter.Status != "" && filter.Status != "all" {
		q = q.Where(sunousagelog.StatusEQ(filter.Status))
	}
	if filter.Operation != "" && filter.Operation != "all" {
		q = q.Where(sunousagelog.OperationEQ(filter.Operation))
	}
	if filter.Model != "" && filter.Model != "all" {
		q = q.Where(sunousagelog.ModelEQ(filter.Model))
	}
	if filter.KeyID != nil {
		q = q.Where(sunousagelog.APIKeyIDEQ(*filter.KeyID))
	}
	if filter.AccountID != nil {
		q = q.Where(sunousagelog.AccountIDEQ(*filter.AccountID))
	}

	rows, err := q.Order(ent.Desc(sunousagelog.FieldCreatedAt)).All(ctx)
	if err != nil {
		return nil, 0, err
	}

	needle := strings.ToLower(strings.TrimSpace(filter.Query))
	filtered := make([]*biz.SunoUsageLog, 0, len(rows))
	for _, row := range rows {
		item := sunoUsageLogToBiz(row)
		if filter.FailoverOnly && len(item.Attempts) <= 1 {
			continue
		}
		if needle != "" && !usageLogMatchesQuery(item, needle) {
			continue
		}
		filtered = append(filtered, item)
	}

	total := int64(len(filtered))
	if filter.Offset >= len(filtered) {
		return []*biz.SunoUsageLog{}, total, nil
	}
	end := filter.Offset + filter.Limit
	if filter.Limit <= 0 || end > len(filtered) {
		end = len(filtered)
	}
	return filtered[filter.Offset:end], total, nil
}

func (r *sunoUsageLogRepo) ListSince(ctx context.Context, since time.Time) ([]*biz.SunoUsageLog, error) {
	rows, err := r.data.db.SunoUsageLog.Query().
		Where(sunousagelog.CreatedAtGTE(since)).
		Order(ent.Desc(sunousagelog.FieldCreatedAt)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoUsageLog, 0, len(rows))
	for _, row := range rows {
		out = append(out, sunoUsageLogToBiz(row))
	}
	return out, nil
}

func (r *sunoUsageLogRepo) DistinctModels(ctx context.Context) ([]string, error) {
	models, err := r.data.db.SunoUsageLog.Query().
		Where(sunousagelog.ModelNEQ("")).
		GroupBy(sunousagelog.FieldModel).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	slices.Sort(models)
	return models, nil
}

func sunoUsageLogToBiz(row *ent.SunoUsageLog) *biz.SunoUsageLog {
	attempts := make([]biz.SunoUsageAttempt, 0, len(row.Attempts))
	for _, a := range row.Attempts {
		attempts = append(attempts, biz.SunoUsageAttempt{
			N:           a.N,
			AccountID:   a.AccountID,
			AccountName: a.AccountName,
			Outcome:     a.Outcome,
			HTTPStatus:  a.HTTPStatus,
			DurationMs:  a.DurationMs,
			Error:       a.Error,
		})
	}
	clips := make([]biz.SunoUsageClip, 0, len(row.Clips))
	for _, c := range row.Clips {
		clips = append(clips, biz.SunoUsageClip{
			ID:          c.ID,
			Title:       c.Title,
			DurationSec: c.DurationSec,
			Status:      c.Status,
		})
	}
	out := &biz.SunoUsageLog{
		ID:         row.RequestID,
		At:         row.CreatedAt,
		KeyID:      row.APIKeyID,
		KeyName:    row.APIKeyName,
		Operation:  row.Operation,
		Model:      row.Model,
		Endpoint:   row.Endpoint,
		Status:     row.Status,
		AccountID:  row.AccountID,
		Attempts:   attempts,
		Clips:      clips,
		Credits:    row.Credits,
		DurationMs: row.DurationMs,
		ClientIP:   row.ClientIP,
		UserAgent:  row.UserAgent,
	}
	if row.TaskID != nil {
		out.TaskID = *row.TaskID
	}
	if row.ErrorType != nil {
		out.ErrorType = *row.ErrorType
	}
	if row.ErrorMessage != nil {
		out.ErrorMessage = *row.ErrorMessage
	}
	if row.AccountName != nil {
		out.AccountName = *row.AccountName
	}
	return out
}

func usageLogMatchesQuery(entry *biz.SunoUsageLog, needle string) bool {
	if strings.Contains(strings.ToLower(entry.ID), needle) ||
		strings.Contains(strings.ToLower(entry.TaskID), needle) ||
		strings.Contains(strings.ToLower(entry.ClientIP), needle) ||
		strings.Contains(strings.ToLower(entry.ErrorMessage), needle) ||
		strings.Contains(strings.ToLower(entry.Endpoint), needle) ||
		strings.Contains(strings.ToLower(entry.KeyName), needle) ||
		strings.Contains(strings.ToLower(entry.AccountName), needle) {
		return true
	}
	for _, c := range entry.Clips {
		if strings.Contains(strings.ToLower(c.ID), needle) ||
			strings.Contains(strings.ToLower(c.Title), needle) {
			return true
		}
	}
	return false
}
