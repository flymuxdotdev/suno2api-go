package data

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	sunoStemGroupTTL     = 24 * time.Hour
	sunoUploadSessionTTL = time.Hour
)

type sunoStemGroupRecord struct {
	ID            string   `json:"id"`
	SourceAudioID string   `json:"source_audio_id"`
	Mode          string   `json:"mode"`
	CreatedAt     string   `json:"created_at"`
	StemClipIDs   []string `json:"stem_clip_ids"`
}

type sunoUploadSessionRecord struct {
	ID        string `json:"id"`
	ObjectKey string `json:"object_key"`
	Title     string `json:"title,omitempty"`
	ExpiresAt string `json:"expires_at"`
}

// --- Cluster-safe single-key Redis helpers (with in-memory test fallback) ---

func (d *sunoOAuthDriver) saveDriverJSON(ctx context.Context, key string, val any, ttl time.Duration) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	if d.data != nil && d.data.rdb != nil {
		return d.data.rdb.Set(ctx, key, raw, ttl).Err()
	}
	d.memMu.Lock()
	defer d.memMu.Unlock()
	if d.memKV == nil {
		d.memKV = make(map[string][]byte)
	}
	d.memKV[key] = raw
	return nil
}

func (d *sunoOAuthDriver) loadDriverJSON(ctx context.Context, key string, dst any) (bool, error) {
	if d.data != nil && d.data.rdb != nil {
		raw, err := d.data.rdb.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, json.Unmarshal(raw, dst)
	}
	d.memMu.Lock()
	raw, ok := d.memKV[key]
	d.memMu.Unlock()
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, dst)
}

func (d *sunoOAuthDriver) deleteDriverKey(ctx context.Context, key string) {
	if d.data != nil && d.data.rdb != nil {
		_ = d.data.rdb.Del(ctx, key).Err()
		return
	}
	d.memMu.Lock()
	delete(d.memKV, key)
	d.memMu.Unlock()
}

// --- Stems Creation & Group Polling ---

func (d *sunoOAuthDriver) handleCreateStems(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Mode string `json:"mode"`
	}
	if len(in.Body) > 0 {
		_ = json.Unmarshal(in.Body, &req)
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "two"
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if mode == "twelve" {
		body["stem_type_id"] = 91
	}
	var out studioGenerateResponse
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/edit/stem/"+url.PathEscape(clipID), in.AccessToken, body, &out)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}

	groupID := strings.TrimSpace(out.ID)
	if groupID == "" {
		groupID = uuid.NewString()
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	stemIDs := make([]string, 0, len(out.Clips))
	for _, c := range out.Clips {
		if id := strings.TrimSpace(c.ID); id != "" {
			stemIDs = append(stemIDs, id)
		}
	}
	rec := sunoStemGroupRecord{
		ID:            groupID,
		SourceAudioID: clipID,
		Mode:          mode,
		CreatedAt:     nowStr,
		StemClipIDs:   stemIDs,
	}
	_ = d.saveDriverJSON(ctx, redisKey("suno", "stems", groupID), rec, sunoStemGroupTTL)

	stems := buildV0StemsFromStudioClips(out.Clips)
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":              groupID,
		"source_audio_id": clipID,
		"mode":            mode,
		"status":          aggregateStemGroupStatus(stems),
		"created_at":      nowStr,
		"stems":           stems,
	}), nil
}

func (d *sunoOAuthDriver) handleGetStems(ctx context.Context, in biz.SunoUpstreamRequest, clipID, groupID string) (*biz.SunoUpstreamResponse, error) {
	var rec sunoStemGroupRecord
	ok, err := d.loadDriverJSON(ctx, redisKey("suno", "stems", groupID), &rec)
	if err != nil {
		return nil, err
	}
	if !ok || (rec.SourceAudioID != "" && rec.SourceAudioID != clipID) {
		return v0DriverError(http.StatusNotFound, "not_found", "Stem group not found"), nil
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}

	var clips []studioClipInfo
	if len(rec.StemClipIDs) > 0 {
		feedBody := map[string]any{
			"filters": map[string]any{
				"ids": map[string]any{
					"presence": "True",
					"clipIds":  rec.StemClipIDs,
				},
			},
			"limit": len(rec.StemClipIDs),
		}
		var feed struct {
			Clips []studioClipInfo `json:"clips"`
		}
		status, raw, ferr := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/feed/v3", in.AccessToken, feedBody, &feed)
		if ferr != nil {
			return nil, ferr
		}
		if status < 200 || status >= 300 {
			return passthroughStudioError(status, raw), nil
		}
		byID := make(map[string]studioClipInfo, len(feed.Clips))
		for _, c := range feed.Clips {
			byID[strings.TrimSpace(c.ID)] = c
		}
		for _, id := range rec.StemClipIDs {
			if c, found := byID[id]; found {
				clips = append(clips, c)
			} else {
				clips = append(clips, studioClipInfo{ID: id, Status: "submitted"})
			}
		}
	}

	stems := buildV0StemsFromStudioClips(clips)
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":              rec.ID,
		"source_audio_id": rec.SourceAudioID,
		"mode":            rec.Mode,
		"status":          aggregateStemGroupStatus(stems),
		"created_at":      rec.CreatedAt,
		"stems":           stems,
	}), nil
}

func buildV0StemsFromStudioClips(clips []studioClipInfo) []map[string]any {
	stems := make([]map[string]any, 0, len(clips))
	takeCount := make(map[string]int)
	for _, c := range clips {
		id := strings.TrimSpace(c.ID)
		if id == "" {
			continue
		}
		name := parseStemPartName(c)
		takeCount[name]++
		item := map[string]any{
			"name":     name,
			"audio_id": id,
			"take":     takeCount[name],
			"status":   normalizeStemStatus(c.Status),
		}
		if _, _, dur := parseStudioClipMeta(c.Metadata); dur > 0 {
			item["duration"] = dur
		}
		stems = append(stems, item)
	}
	return stems
}

func parseStemPartName(clip studioClipInfo) string {
	// Studio stem titles typically end with "(Vocals)" / "(Instrumental)" / "(Drums)".
	title := strings.TrimSpace(clip.Title)
	if l := strings.LastIndex(title, "("); l >= 0 {
		if r := strings.LastIndex(title, ")"); r > l {
			if part := strings.ToLower(strings.TrimSpace(title[l+1 : r])); part != "" {
				return part
			}
		}
	}
	if len(clip.Metadata) > 0 {
		var m struct {
			StemType string `json:"stem_type"`
			Type     string `json:"type"`
		}
		if json.Unmarshal(clip.Metadata, &m) == nil {
			if s := strings.ToLower(strings.TrimSpace(m.StemType)); s != "" {
				return s
			}
		}
	}
	return "stem"
}

func normalizeStemStatus(raw string) string {
	switch normalizeStudioClipStatus(raw) {
	case biz.ClipUpstreamComplete:
		return "complete"
	case biz.ClipUpstreamError:
		return "error"
	default:
		return "pending"
	}
}

func aggregateStemGroupStatus(stems []map[string]any) string {
	if len(stems) == 0 {
		return "pending"
	}
	var complete, errored, pending int
	for _, s := range stems {
		switch s["status"] {
		case "complete":
			complete++
		case "error":
			errored++
		default:
			pending++
		}
	}
	if pending > 0 {
		return "pending"
	}
	if complete == len(stems) {
		return "complete"
	}
	if errored == len(stems) {
		return "error"
	}
	return "partial"
}

// --- Upload Sessions (Presigned PUT via ObjectStore -> 4-Step Studio Upload) ---

func (d *sunoOAuthDriver) handleCreateUploadSession(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	if d.store == nil {
		return v0DriverError(http.StatusServiceUnavailable, "storage_unavailable", "Object storage is not configured for upload sessions"), nil
	}
	var req struct {
		Title string `json:"title"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	sessionID := uuid.NewString()
	objectKey := "uploads/sessions/" + sessionID
	putURL, err := d.store.PresignPut(ctx, objectKey, sunoUploadSessionTTL)
	if err != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to create presigned upload URL"), nil
	}
	expiresAt := time.Now().UTC().Add(sunoUploadSessionTTL).Format(time.RFC3339)
	rec := sunoUploadSessionRecord{
		ID:        sessionID,
		ObjectKey: objectKey,
		Title:     strings.TrimSpace(req.Title),
		ExpiresAt: expiresAt,
	}
	if err := d.saveDriverJSON(ctx, redisKey("suno", "upload_session", sessionID), rec, sunoUploadSessionTTL); err != nil {
		return nil, err
	}
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":              sessionID,
		"expires_at":      expiresAt,
		"upload_page_url": putURL,
		"upload_url":      putURL,
	}), nil
}

func (d *sunoOAuthDriver) handleCompleteUploadSession(ctx context.Context, in biz.SunoUpstreamRequest, sessionID string) (*biz.SunoUpstreamResponse, error) {
	if d.store == nil {
		return v0DriverError(http.StatusServiceUnavailable, "storage_unavailable", "Object storage is not configured for upload sessions"), nil
	}
	var req struct {
		Title string `json:"title"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	key := redisKey("suno", "upload_session", sessionID)
	var rec sunoUploadSessionRecord
	ok, err := d.loadDriverJSON(ctx, key, &rec)
	if err != nil {
		return nil, err
	}
	if !ok {
		return v0DriverError(http.StatusNotFound, "not_found", "Upload session not found or expired"), nil
	}

	info, err := d.store.Stat(ctx, rec.ObjectKey)
	if errors.Is(err, biz.ErrObjectNotFound) || (err == nil && info.Size == 0) {
		return v0DriverError(http.StatusConflict, "upload_not_ready", "Uploaded file has not arrived yet"), nil
	}
	if err != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to inspect uploaded file"), nil
	}

	rc, err := d.store.Open(ctx, rec.ObjectKey)
	if errors.Is(err, biz.ErrObjectNotFound) {
		return v0DriverError(http.StatusConflict, "upload_not_ready", "Uploaded file has not arrived yet"), nil
	}
	if err != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to read uploaded file"), nil
	}
	fileBytes, readErr := io.ReadAll(io.LimitReader(rc, sunoMaxCiphertextBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to read uploaded file"), nil
	}
	if len(fileBytes) == 0 {
		return v0DriverError(http.StatusConflict, "upload_not_ready", "Uploaded file is empty"), nil
	}
	if len(fileBytes) > sunoMaxCiphertextBytes {
		return v0DriverError(http.StatusRequestEntityTooLarge, "payload_too_large", "Uploaded file exceeds maximum allowed size"), nil
	}

	filename := strings.TrimSpace(req.Title)
	if filename == "" {
		filename = rec.Title
	}
	resp, uerr := d.uploadAudioBytes(ctx, in, fileBytes, filename)
	if uerr != nil {
		return nil, uerr
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_ = d.store.Delete(ctx, rec.ObjectKey)
		d.deleteDriverKey(ctx, key)
	}
	return resp, nil
}
