package data

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/predicate"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoclip"
	"github.com/google/uuid"

	"entgo.io/ent/dialect/sql"
)

type sunoClipRepo struct {
	data *Data
}

// NewSunoClipRepo constructs the Postgres-backed SunoClipRepo.
func NewSunoClipRepo(d *Data) biz.SunoClipRepo {
	return &sunoClipRepo{data: d}
}

func (r *sunoClipRepo) UpsertSubmitted(ctx context.Context, c *biz.SunoClip) error {
	if c == nil || c.ClipID == "" {
		return nil
	}
	err := r.data.db.SunoClip.Create().
		SetClipID(c.ClipID).
		SetNillableTaskID(c.TaskID).
		SetAccountID(c.AccountID).
		SetAPIKeyID(c.APIKeyID).
		SetRequestID(c.RequestID).
		SetOperation(c.Operation).
		SetUpstreamStatus(c.UpstreamStatus).
		SetMediaStatus(c.MediaStatus).
		SetTitle(c.Title).
		SetModel(c.Model).
		SetStyle(c.Style).
		SetLyrics(c.Lyrics).
		SetDescription(c.Description).
		SetClipType(c.ClipType).
		SetNillableDuration(c.Duration).
		SetSongURL(c.SongURL).
		SetUpstreamCreatedAt(c.UpstreamCreatedAt).
		SetShadowClipID(c.ShadowClipID).
		SetCreditsUsed(c.CreditsUsed).
		OnConflictColumns(sunoclip.FieldClipID).
		Ignore().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("upsert suno clip: %w", err)
	}
	return nil
}

func (r *sunoClipRepo) GetByClipID(ctx context.Context, clipID string) (*biz.SunoClip, error) {
	return getSunoClip(ctx, r.data.db, clipID)
}

func getSunoClip(ctx context.Context, c *ent.Client, clipID string) (*biz.SunoClip, error) {
	row, err := c.SunoClip.Query().
		Where(sunoclip.ClipIDEQ(clipID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, biz.ErrSunoClipNotFound
	}
	if err != nil {
		return nil, err
	}
	return sunoClipToBiz(row), nil
}

func (r *sunoClipRepo) ListByTaskID(ctx context.Context, taskID uuid.UUID) ([]*biz.SunoClip, error) {
	rows, err := r.data.db.SunoClip.Query().
		Where(sunoclip.TaskIDEQ(taskID)).
		Order(sunoclip.ByCreatedAt(sql.OrderAsc()), sunoclip.ByClipID(sql.OrderAsc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoClip, len(rows))
	for i, row := range rows {
		out[i] = sunoClipToBiz(row)
	}
	return out, nil
}

func (r *sunoClipRepo) UpdateUpstream(ctx context.Context, clipID string, upd biz.SunoClipUpstreamUpdate) (*biz.SunoClip, bool, error) {
	// The update and the read that reports it share a transaction: a read
	// that fails rolls the update back, so a retry finds it still to do
	// instead of mistaking its own write for someone else's.
	var clip *biz.SunoClip
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		q := c.SunoClip.Update().
			Where(
				sunoclip.ClipIDEQ(clipID),
				sunoclip.UpstreamStatusNotIn(
					biz.ClipUpstreamComplete,
					biz.ClipUpstreamError,
					biz.ClipUpstreamUnknown,
				),
			).
			SetUpstreamStatus(upd.UpstreamStatus)

		if upd.ErrorStage != nil {
			q.SetErrorStage(*upd.ErrorStage)
		}
		if upd.ErrorMessage != nil {
			q.SetErrorMessage(*upd.ErrorMessage)
		}
		if upd.Title != nil {
			q.SetTitle(*upd.Title)
		}
		if upd.Model != nil {
			q.SetModel(*upd.Model)
		}
		if upd.Style != nil {
			q.SetStyle(*upd.Style)
		}
		if upd.Lyrics != nil {
			q.SetLyrics(*upd.Lyrics)
		}
		if upd.Description != nil {
			q.SetDescription(*upd.Description)
		}
		if upd.ClipType != nil {
			q.SetClipType(*upd.ClipType)
		}
		if upd.Duration != nil {
			q.SetDuration(*upd.Duration)
		}
		if upd.SongURL != nil {
			q.SetSongURL(*upd.SongURL)
		}
		if upd.UpstreamCreatedAt != nil {
			q.SetUpstreamCreatedAt(*upd.UpstreamCreatedAt)
		}
		if upd.UpstreamAudioURL != nil {
			q.SetUpstreamAudioURL(*upd.UpstreamAudioURL)
		}
		if upd.UpstreamCoverURL != nil {
			q.SetUpstreamCoverURL(*upd.UpstreamCoverURL)
		}
		if upd.UpstreamCoverLargeURL != nil {
			q.SetUpstreamCoverLargeURL(*upd.UpstreamCoverLargeURL)
		}
		if upd.CreditsUsed != nil {
			q.SetCreditsUsed(*upd.CreditsUsed)
		}

		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		if applied && upd.Title != nil {
			if title := strings.TrimSpace(*upd.Title); title != "" {
				if _, err := c.SunoClip.Update().
					Where(sunoclip.ClipIDEQ(clipID), sunoclip.TitleEQ("")).
					SetTitle(title).
					Save(ctx); err != nil {
					return err
				}
			}
		}
		clip, err = getSunoClip(ctx, c, clipID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return clip, applied, nil
}

func (r *sunoClipRepo) UpdateMedia(ctx context.Context, clipID string, upd biz.SunoClipMediaUpdate) (*biz.SunoClip, bool, error) {
	// The update and the read that reports it share a transaction: a read
	// that fails rolls the update back, so a retry finds it still to do
	// instead of mistaking its own write for someone else's.
	var clip *biz.SunoClip
	var applied bool
	err := withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		c := tx.Client()
		preds := []predicate.SunoClip{
			sunoclip.ClipIDEQ(clipID),
		}
		if upd.AllowFromFailed {
			preds = append(preds, sunoclip.MediaStatusNEQ(biz.ClipMediaReady))
		} else {
			preds = append(preds, sunoclip.MediaStatusNotIn(biz.ClipMediaReady, biz.ClipMediaFailed))
		}
		q := c.SunoClip.Update().Where(preds...)

		if upd.MediaStatus != nil {
			q.SetMediaStatus(*upd.MediaStatus)
		}
		if upd.ErrorStage != nil {
			q.SetErrorStage(*upd.ErrorStage)
		}
		if upd.ErrorMessage != nil {
			q.SetErrorMessage(*upd.ErrorMessage)
		}
		if upd.AudioObjectKey != nil {
			q.SetAudioObjectKey(*upd.AudioObjectKey)
		}
		if upd.CoverObjectKey != nil {
			q.SetCoverObjectKey(*upd.CoverObjectKey)
		}
		if upd.CoverLargeObjectKey != nil {
			q.SetCoverLargeObjectKey(*upd.CoverLargeObjectKey)
		}

		n, err := q.Save(ctx)
		if err != nil {
			return err
		}
		applied = n > 0
		if applied && upd.Title != nil {
			if title := strings.TrimSpace(*upd.Title); title != "" {
				if _, err := c.SunoClip.Update().
					Where(sunoclip.ClipIDEQ(clipID), sunoclip.TitleEQ("")).
					SetTitle(title).
					Save(ctx); err != nil {
					return err
				}
			}
		}
		clip, err = getSunoClip(ctx, c, clipID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return clip, applied, nil
}

func (r *sunoClipRepo) ListStale(ctx context.Context, before time.Time, limit int) ([]*biz.SunoClip, error) {
	if limit <= 0 {
		return nil, nil
	}
	// Still in the making: Suno has not answered, or has and the media has
	// not arrived.
	rows, err := r.data.db.SunoClip.Query().
		Where(
			sunoclip.UpdatedAtLT(before),
			sunoclip.Or(
				sunoclip.UpstreamStatusIn(biz.ClipUpstreamSubmitted, biz.ClipUpstreamQueued, biz.ClipUpstreamStreaming),
				sunoclip.And(
					sunoclip.UpstreamStatusEQ(biz.ClipUpstreamComplete),
					sunoclip.MediaStatusIn(biz.ClipMediaPending, biz.ClipMediaProcessing),
				),
			),
		).
		Order(sunoclip.ByUpdatedAt(sql.OrderAsc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoClip, len(rows))
	for i, row := range rows {
		out[i] = sunoClipToBiz(row)
	}
	return out, nil
}

func (r *sunoClipRepo) SetShadowClipID(ctx context.Context, clipID, shadowClipID string) error {
	_, err := r.data.db.SunoClip.Update().
		Where(sunoclip.ClipIDEQ(clipID)).
		SetShadowClipID(shadowClipID).
		Save(ctx)
	return err
}

func sunoClipToBiz(row *ent.SunoClip) *biz.SunoClip {
	if row == nil {
		return nil
	}
	return &biz.SunoClip{
		ID:                    row.ID,
		ClipID:                row.ClipID,
		TaskID:                row.TaskID,
		AccountID:             row.AccountID,
		APIKeyID:              row.APIKeyID,
		RequestID:             row.RequestID,
		Operation:             row.Operation,
		UpstreamStatus:        row.UpstreamStatus,
		MediaStatus:           row.MediaStatus,
		ErrorStage:            row.ErrorStage,
		ErrorMessage:          row.ErrorMessage,
		Title:                 row.Title,
		Model:                 row.Model,
		Style:                 row.Style,
		Lyrics:                row.Lyrics,
		Description:           row.Description,
		ClipType:              row.ClipType,
		Duration:              row.Duration,
		SongURL:               row.SongURL,
		UpstreamCreatedAt:     row.UpstreamCreatedAt,
		UpstreamAudioURL:      row.UpstreamAudioURL,
		UpstreamCoverURL:      row.UpstreamCoverURL,
		UpstreamCoverLargeURL: row.UpstreamCoverLargeURL,
		AudioObjectKey:        row.AudioObjectKey,
		CoverObjectKey:        row.CoverObjectKey,
		CoverLargeObjectKey:   row.CoverLargeObjectKey,
		ShadowClipID:          row.ShadowClipID,
		CreditsUsed:           row.CreditsUsed,
		CreatedAt:             row.CreatedAt,
		UpdatedAt:             row.UpdatedAt,
	}
}
