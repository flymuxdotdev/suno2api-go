package data

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/schema"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunousagelog"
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
			ID:           c.ID,
			Title:        c.Title,
			DurationSec:  c.DurationSec,
			Status:       c.Status,
			ErrorStage:   c.ErrorStage,
			ErrorMessage: c.ErrorMessage,
		})
	}

	b := r.data.jobClient(ctx).SunoUsageLog.Create().
		SetRequestID(entry.ID).
		SetAPIKeyID(entry.KeyID).
		SetAPIKeyName(entry.KeyName).
		SetOperation(entry.Operation).
		SetModel(entry.Model).
		SetRequestedModel(entry.RequestedModel).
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
	if entry.RequestParams != nil {
		b.SetRequestParams(usageRequestParamsToSchema(entry.RequestParams))
	}
	if !entry.At.IsZero() {
		b.SetCreatedAt(entry.At)
	}
	return b.Exec(ctx)
}

func (r *sunoUsageLogRepo) GetByRequestID(ctx context.Context, requestID string) (*biz.SunoUsageLog, error) {
	row, err := r.data.db.SunoUsageLog.Query().
		Where(sunousagelog.RequestIDEQ(requestID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sunoUsageLogToBiz(row), nil
}

func (r *sunoUsageLogRepo) UpdateByRequestID(ctx context.Context, requestID string, upd biz.SunoUsageLogUpdate) error {
	q := r.data.db.SunoUsageLog.Update().
		Where(sunousagelog.RequestIDEQ(requestID))
	if upd.TaskID != nil {
		if *upd.TaskID == "" {
			q.ClearTaskID()
		} else {
			q.SetTaskID(*upd.TaskID)
		}
	}
	if upd.Model != nil {
		q.SetModel(*upd.Model)
	}
	if upd.Status != nil {
		q.SetStatus(*upd.Status)
	}
	if upd.ErrorType != nil {
		if *upd.ErrorType == "" {
			q.ClearErrorType()
		} else {
			q.SetErrorType(*upd.ErrorType)
		}
	}
	if upd.ErrorMessage != nil {
		if *upd.ErrorMessage == "" {
			q.ClearErrorMessage()
		} else {
			q.SetErrorMessage(*upd.ErrorMessage)
		}
	}
	if upd.AccountID != nil {
		q.SetAccountID(*upd.AccountID)
	}
	if upd.AccountName != nil {
		q.SetAccountName(*upd.AccountName)
	}
	if upd.HasAttempts {
		attempts := make([]schema.SunoUsageLogAttempt, 0, len(upd.Attempts))
		for _, a := range upd.Attempts {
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
		q.SetAttempts(attempts)
	}
	if upd.HasClips {
		clips := make([]schema.SunoUsageLogClip, 0, len(upd.Clips))
		for _, c := range upd.Clips {
			clips = append(clips, schema.SunoUsageLogClip{
				ID:           c.ID,
				Title:        c.Title,
				DurationSec:  c.DurationSec,
				Status:       c.Status,
				ErrorStage:   c.ErrorStage,
				ErrorMessage: c.ErrorMessage,
			})
		}
		q.SetClips(clips)
	}
	if upd.Credits != nil {
		q.SetCredits(*upd.Credits)
	}
	if upd.DurationMs != nil {
		q.SetDurationMs(*upd.DurationMs)
	}
	_, err := q.Save(ctx)
	return err
}

func (r *sunoUsageLogRepo) SyncClipByRequestID(ctx context.Context, requestID string, clip biz.SunoUsageClip, model string, creditDelta int) error {
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(clip.ID) == "" {
		return nil
	}
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	row, err := lockRows(r.data.dialect, tx.SunoUsageLog.Query().
		Where(sunousagelog.RequestIDEQ(requestID))).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	clips := make([]schema.SunoUsageLogClip, len(row.Clips))
	copy(clips, row.Clips)
	matched := false
	for i := range clips {
		if clips[i].ID != clip.ID {
			continue
		}
		if clip.Title != "" {
			clips[i].Title = clip.Title
		}
		if clip.DurationSec != nil {
			v := *clip.DurationSec
			clips[i].DurationSec = &v
		}
		if clip.Status != "" {
			clips[i].Status = clip.Status
		}
		if clip.ErrorStage != "" {
			clips[i].ErrorStage = clip.ErrorStage
		}
		if clip.ErrorMessage != "" {
			clips[i].ErrorMessage = clip.ErrorMessage
		}
		matched = true
		break
	}
	if !matched {
		var dur *int
		if clip.DurationSec != nil {
			v := *clip.DurationSec
			dur = &v
		}
		clips = append(clips, schema.SunoUsageLogClip{
			ID:           clip.ID,
			Title:        clip.Title,
			DurationSec:  dur,
			Status:       clip.Status,
			ErrorStage:   clip.ErrorStage,
			ErrorMessage: clip.ErrorMessage,
		})
	}

	upd := tx.SunoUsageLog.UpdateOneID(row.ID).SetClips(clips)
	// A request whose every clip has ended does not stay running, whatever
	// became of the task that was to close it.
	statuses := make([]string, len(clips))
	for i := range clips {
		statuses[i] = clips[i].Status
	}
	if status, over := biz.UsageStatusOnceEveryClipEnded(row.Status, statuses); over {
		upd.SetStatus(status)
	}
	if strings.TrimSpace(row.Model) == "" && strings.TrimSpace(model) != "" {
		upd.SetModel(strings.TrimSpace(model))
	}
	if creditDelta != 0 {
		nextCredits := row.Credits + creditDelta
		if nextCredits < 0 {
			nextCredits = 0
		}
		upd.SetCredits(nextCredits)
	}
	if err := upd.Exec(ctx); err != nil {
		return err
	}
	return tx.Commit()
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
		q = q.Where(sunousagelog.Or(
			sunousagelog.ModelEQ(filter.Model),
			sunousagelog.RequestedModelEQ(filter.Model),
		))
	}
	if filter.KeyID != nil {
		q = q.Where(sunousagelog.APIKeyIDEQ(*filter.KeyID))
	}
	if filter.AccountID != nil {
		q = q.Where(sunousagelog.AccountIDEQ(*filter.AccountID))
	}

	needle := strings.ToLower(strings.TrimSpace(filter.Query))
	if needle == "" && !filter.FailoverOnly {
		total, err := q.Clone().Count(ctx)
		if err != nil {
			return nil, 0, err
		}
		if total == 0 || filter.Offset >= total {
			return []*biz.SunoUsageLog{}, int64(total), nil
		}
		page := q.Order(ent.Desc(sunousagelog.FieldCreatedAt))
		if filter.Offset > 0 {
			page = page.Offset(filter.Offset)
		}
		if filter.Limit > 0 {
			page = page.Limit(filter.Limit)
		}
		rows, err := page.All(ctx)
		if err != nil {
			return nil, 0, err
		}
		out := make([]*biz.SunoUsageLog, len(rows))
		for i, row := range rows {
			out[i] = sunoUsageLogToBiz(row)
		}
		return out, int64(total), nil
	}

	rows, err := q.Order(ent.Desc(sunousagelog.FieldCreatedAt)).All(ctx)
	if err != nil {
		return nil, 0, err
	}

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
	requested, err := r.data.db.SunoUsageLog.Query().
		Where(sunousagelog.RequestedModelNEQ("")).
		GroupBy(sunousagelog.FieldRequestedModel).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(models)+len(requested))
	out := make([]string, 0, len(models)+len(requested))
	for _, m := range append(models, requested...) {
		if m == "" {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	slices.Sort(out)
	return out, nil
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
			ID:           c.ID,
			Title:        c.Title,
			DurationSec:  c.DurationSec,
			Status:       c.Status,
			ErrorStage:   c.ErrorStage,
			ErrorMessage: c.ErrorMessage,
		})
	}
	out := &biz.SunoUsageLog{
		ID:             row.RequestID,
		At:             row.CreatedAt,
		KeyID:          row.APIKeyID,
		KeyName:        row.APIKeyName,
		Operation:      row.Operation,
		Model:          row.Model,
		RequestedModel: row.RequestedModel,
		Endpoint:       row.Endpoint,
		Status:         row.Status,
		AccountID:      row.AccountID,
		Attempts:       attempts,
		Clips:          clips,
		Credits:        row.Credits,
		DurationMs:     row.DurationMs,
		ClientIP:       row.ClientIP,
		UserAgent:      row.UserAgent,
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
	if row.RequestParams != nil {
		out.RequestParams = usageRequestParamsToBiz(row.RequestParams)
	}
	return out
}

func usageRequestParamsToSchema(p *biz.SunoUsageRequestParams) *schema.SunoUsageLogRequestParams {
	if p == nil {
		return nil
	}
	return &schema.SunoUsageLogRequestParams{
		Title:          p.Title,
		Description:    p.Description,
		Style:          p.Style,
		NegativeStyle:  p.NegativeStyle,
		Lyrics:         p.Lyrics,
		Instrumental:   p.Instrumental,
		VocalGender:    p.VocalGender,
		Weirdness:      p.Weirdness,
		StyleInfluence: p.StyleInfluence,
		AudioInfluence: p.AudioInfluence,
		Variety:        p.Variety,
		Duration:       p.Duration,
		VoiceID:        p.VoiceID,
		MaxMode:        p.MaxMode,
	}
}

func usageRequestParamsToBiz(p *schema.SunoUsageLogRequestParams) *biz.SunoUsageRequestParams {
	if p == nil {
		return nil
	}
	return &biz.SunoUsageRequestParams{
		Title:          p.Title,
		Description:    p.Description,
		Style:          p.Style,
		NegativeStyle:  p.NegativeStyle,
		Lyrics:         p.Lyrics,
		Instrumental:   p.Instrumental,
		VocalGender:    p.VocalGender,
		Weirdness:      p.Weirdness,
		StyleInfluence: p.StyleInfluence,
		AudioInfluence: p.AudioInfluence,
		Variety:        p.Variety,
		Duration:       p.Duration,
		VoiceID:        p.VoiceID,
		MaxMode:        p.MaxMode,
	}
}

func usageLogMatchesQuery(entry *biz.SunoUsageLog, needle string) bool {
	if strings.Contains(strings.ToLower(entry.ID), needle) ||
		strings.Contains(strings.ToLower(entry.TaskID), needle) ||
		strings.Contains(strings.ToLower(entry.ClientIP), needle) ||
		strings.Contains(strings.ToLower(entry.ErrorMessage), needle) ||
		strings.Contains(strings.ToLower(entry.Endpoint), needle) ||
		strings.Contains(strings.ToLower(entry.Model), needle) ||
		strings.Contains(strings.ToLower(entry.RequestedModel), needle) ||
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
