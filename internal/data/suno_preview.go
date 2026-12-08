package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/go-kratos/kratos/v3/log"
)

// Suno adds samples to a free account's answer. Asked for v6-mini, a free
// account was answered with four clips (2026-11-27): the pair it asked for,
// and before it two minute-long clips made with v6, which Suno marks
// metadata.type "preview" and gives a preview_seconds field. They are not
// what the client asked for, so they are left out before anything is
// recorded, returned or charged.

// previewVerdict is what a clip says about being a sample.
type previewVerdict int

const (
	previewUnknown previewVerdict = iota
	previewYes
	previewNo
)

// previewByType reads Suno's own marks: metadata.type and preview_seconds.
func previewByType(c studioClipInfo) previewVerdict {
	if hasPositivePreviewSeconds(c.PreviewSeconds) {
		return previewYes
	}
	var meta struct {
		Type string `json:"type"`
	}
	if len(c.Metadata) == 0 || json.Unmarshal(c.Metadata, &meta) != nil {
		return previewUnknown
	}
	switch t := strings.ToLower(strings.TrimSpace(meta.Type)); t {
	case "":
		return previewUnknown
	case "preview":
		return previewYes
	default:
		return previewNo
	}
}

func hasPositivePreviewSeconds(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var f float64
	if json.Unmarshal(trimmed, &f) == nil {
		return f > 0
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return parsed > 0
		}
	}
	return false
}

// previewByModel calls a clip a sample when it was made with another model
// than the one asked for.
func previewByModel(c studioClipInfo, studioModel string) previewVerdict {
	name := strings.TrimSpace(c.ModelName)
	if name == "" || studioModel == "" {
		return previewUnknown
	}
	if strings.EqualFold(name, studioModel) {
		return previewNo
	}
	return previewYes
}

// previewKeep is how many clips a submission asked for: Suno's batch_size
// when it says one smaller than what it answered with, else a pair.
func previewKeep(answered, batchSize int) int {
	if batchSize > 0 && batchSize < answered {
		return batchSize
	}
	return 2
}

// dropPreviewClips leaves Suno's samples out of a generation's answer. An
// answer of two clips or fewer is never touched. A larger one is sorted by
// Suno's marks, and failing those by model; it is resolved only when every
// clip is judged by the same rule and what is left is what was asked for.
// Position is never used to decide. ok is false when the answer cannot be
// resolved.
func dropPreviewClips(clips []studioClipInfo, batchSize int, studioModel string) (kept []studioClipInfo, dropped int, ok bool) {
	if len(clips) <= 2 {
		return clips, 0, true
	}
	keep := previewKeep(len(clips), batchSize)
	rules := []func(studioClipInfo) previewVerdict{
		previewByType,
		func(c studioClipInfo) previewVerdict { return previewByModel(c, studioModel) },
	}
	for _, rule := range rules {
		out := make([]studioClipInfo, 0, keep)
		judged := true
		for _, c := range clips {
			switch rule(c) {
			case previewNo:
				out = append(out, c)
			case previewUnknown:
				judged = false
			}
			if !judged {
				break
			}
		}
		if judged {
			if len(out) == keep {
				return out, len(clips) - len(out), true
			}
			if batchSize == len(clips) && len(out) == len(clips) {
				return out, 0, true
			}
		}
	}
	return nil, 0, false
}

// leaveOutPreviews returns the clips of a generation's answer that are what
// the client asked for. When the answer itself does not say which are
// samples, the clips are read back from the feed once, in one request, and
// judged again. ok is false when even that does not settle it.
//
// in carries the token the generation was submitted with. The feed is read
// with a fresh one: a captcha solve or a slow generation may have outlasted
// it, and a refused read-back would throw away clips Suno already charged.
func (d *sunoOAuthDriver) leaveOutPreviews(ctx context.Context, doer sunoDoer, in biz.SunoUpstreamRequest, out studioGenerateResponse, studioModel string) ([]studioClipInfo, bool) {
	kept, dropped, ok := dropPreviewClips(out.Clips, out.BatchSize, studioModel)
	if !ok {
		fed, err := d.fetchStudioClips(ctx, doer, freshAccessToken(ctx, in), out.Clips)
		if err != nil {
			log.Warn("suno samples could not be read back from the feed", "clips", len(out.Clips), "err", err)
		} else {
			kept, dropped, ok = dropPreviewClips(fed, out.BatchSize, studioModel)
		}
	}
	if !ok {
		log.Error("suno answered with more clips than asked for and its samples could not be told apart",
			"clips", describePreviewClips(out.Clips), "batch_size", out.BatchSize, "model", studioModel)
		return nil, false
	}
	if dropped > 0 {
		// Suno has so far put its samples first; say so when that changes.
		if !keptAreLast(out.Clips, kept) {
			log.Warn("suno samples were not where they used to be in the answer", "clips", describePreviewClips(out.Clips))
		}
		log.Info("suno samples left out of a generation", "dropped", dropped, "kept", len(kept), "model", studioModel)
	}
	return kept, true
}

// fetchStudioClips reads the clips of an answer back from the feed in one
// request, in the answer's order. A clip the feed does not return fails it.
func (d *sunoOAuthDriver) fetchStudioClips(ctx context.Context, doer sunoDoer, token string, clips []studioClipInfo) ([]studioClipInfo, error) {
	ids := make([]string, 0, len(clips))
	for _, c := range clips {
		ids = append(ids, strings.TrimSpace(c.ID))
	}
	body := map[string]any{
		"filters": map[string]any{
			"ids": map[string]any{"presence": "True", "clipIds": ids},
		},
		"limit": len(ids),
	}
	var feed struct {
		Clips []studioClipInfo `json:"clips"`
	}
	status, _, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/feed/v3", token, body, &feed)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, errFeedStatus(status)
	}
	byID := make(map[string]studioClipInfo, len(feed.Clips))
	for _, c := range feed.Clips {
		byID[strings.TrimSpace(c.ID)] = c
	}
	out := make([]studioClipInfo, 0, len(ids))
	for _, id := range ids {
		c, found := byID[id]
		if !found {
			return nil, errFeedMissing(id)
		}
		out = append(out, c)
	}
	return out, nil
}

func keptAreLast(all, kept []studioClipInfo) bool {
	off := len(all) - len(kept)
	for i, c := range kept {
		if all[off+i].ID != c.ID {
			return false
		}
	}
	return true
}

func describePreviewClips(clips []studioClipInfo) string {
	parts := make([]string, 0, len(clips))
	for _, c := range clips {
		var meta struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(c.Metadata, &meta)
		parts = append(parts, c.ID+" type="+meta.Type+" model="+c.ModelName+" preview_seconds="+string(c.PreviewSeconds))
	}
	return strings.Join(parts, "; ")
}

func errFeedStatus(status int) error { return fmt.Errorf("feed answered status=%d", status) }

func errFeedMissing(id string) error { return fmt.Errorf("feed did not return clip %s", id) }
