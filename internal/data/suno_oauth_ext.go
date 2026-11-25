package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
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
	sunoStemModelMV      = "chirp-v3-5-b"
	sunoStemTypeID       = 91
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
		Mode     string `json:"mode"`
		StemName string `json:"stem_name"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	stemName := strings.TrimSpace(req.StemName)
	if mode == "" {
		if stemName != "" {
			mode = "extract"
		} else {
			mode = "two"
		}
	}
	var stemTask, groupName string
	switch mode {
	case "two":
		stemTask = "two"
		groupName = "Two"
	case "twelve":
		stemTask = "twelve"
		groupName = "Twelve"
	case "extract":
		if stemName == "" {
			return v0DriverError(http.StatusBadRequest, "invalid_request", `stem_name is required when mode is "extract"`), nil
		}
		stemTask = "extract"
		groupName = stemName
	default:
		return v0DriverError(http.StatusBadRequest, "invalid_request", `mode must be one of "two", "twelve", "extract"`), nil
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	stemTypeID := sunoStemTypeID
	genReq := buildBaseAndroidGenerate(in.Account, sunoStemModelMV, "", "", true, captchaToken)
	genReq.Task = "gen_stem"
	genReq.ContinueClipID = strings.TrimSpace(clipID)
	genReq.IsRemix = true
	genReq.StemTypeID = &stemTypeID
	genReq.StemTypeGroupName = groupName
	genReq.StemTask = stemTask
	if stemTask == "extract" {
		genReq.StemName = stemName
	}

	var out studioGenerateResponse
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/v2/", in.AccessToken, genReq, &out)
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
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}

	var rec sunoStemGroupRecord
	ok, err := d.loadDriverJSON(ctx, redisKey("suno", "stems", groupID), &rec)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Fallback when Redis group state expired: query Suno's clip stems pages directly.
		clips, ferr := d.fetchClipStemsPages(ctx, doer, in.AccessToken, clipID)
		if ferr != nil {
			return nil, ferr
		}
		if len(clips) == 0 {
			return v0DriverError(http.StatusNotFound, "not_found", "Stem group not found"), nil
		}
		stems := buildV0StemsFromStudioClips(clips)
		return v0JSONResponse(http.StatusOK, map[string]any{
			"id":              groupID,
			"source_audio_id": clipID,
			"mode":            "twelve",
			"status":          aggregateStemGroupStatus(stems),
			"created_at":      clips[0].CreatedAt,
			"stems":           stems,
		}), nil
	}
	if rec.SourceAudioID != "" && rec.SourceAudioID != clipID {
		return v0DriverError(http.StatusNotFound, "not_found", "Stem group not found"), nil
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

func (d *sunoOAuthDriver) fetchClipStemsPages(ctx context.Context, doer sunoDoer, bearer, clipID string) ([]studioClipInfo, error) {
	var pagesResp struct {
		Pages int `json:"pages"`
	}
	pagesPath := "/api/clip/" + url.PathEscape(clipID) + "/stems/pages"
	status, _, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, pagesPath, bearer, nil, &pagesResp)
	if err != nil || status < 200 || status >= 300 || pagesResp.Pages <= 0 {
		return nil, err
	}
	maxPages := min(pagesResp.Pages, 16)
	var all []studioClipInfo
	for page := 0; page < maxPages; page++ {
		var pageResp struct {
			Stems []studioClipInfo `json:"stems"`
		}
		pagePath := "/api/clip/" + url.PathEscape(clipID) + "/stems?page=" + strconv.Itoa(page)
		st, _, perr := d.doStudioJSON(ctx, doer, fhttp.MethodGet, pagePath, bearer, nil, &pageResp)
		if perr != nil || st < 200 || st >= 300 {
			break
		}
		all = append(all, pageResp.Stems...)
	}
	return all, nil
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

// --- Audio Analysis (GET /api/gen/{id}/key + GET /api/gen/{id}/downbeats) ---

func (d *sunoOAuthDriver) handleGetAudioAnalysis(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}

	var keyResp struct {
		State string `json:"state"`
		Key   string `json:"key"`
	}
	keyPath := "/api/gen/" + url.PathEscape(clipID) + "/key"
	keyStatus, keyRaw, keyErr := d.doStudioJSON(ctx, doer, fhttp.MethodGet, keyPath, in.AccessToken, nil, &keyResp)
	if keyErr != nil {
		return nil, keyErr
	}

	var dbResp struct {
		State     string      `json:"state"`
		Downbeats [][]float64 `json:"downbeats"`
	}
	dbPath := "/api/gen/" + url.PathEscape(clipID) + "/downbeats"
	dbStatus, dbRaw, dbErr := d.doStudioJSON(ctx, doer, fhttp.MethodGet, dbPath, in.AccessToken, nil, &dbResp)
	if dbErr != nil {
		return nil, dbErr
	}

	// If both endpoints failed with client/auth errors, passthrough the upstream error.
	keyOK := keyStatus >= 200 && keyStatus < 300
	dbOK := dbStatus >= 200 && dbStatus < 300
	if !keyOK && !dbOK {
		if keyStatus == http.StatusNotFound || keyStatus == http.StatusUnauthorized || keyStatus == http.StatusForbidden {
			return passthroughStudioError(keyStatus, keyRaw), nil
		}
		return passthroughStudioError(dbStatus, dbRaw), nil
	}

	isRunning := func(state string) bool {
		switch strings.ToLower(strings.TrimSpace(state)) {
		case "running", "processing", "queued", "pending", "submitted":
			return true
		default:
			return false
		}
	}

	beats := make([]map[string]any, 0, len(dbResp.Downbeats))
	if dbOK {
		for _, pair := range dbResp.Downbeats {
			if len(pair) < 2 {
				continue
			}
			beats = append(beats, map[string]any{
				"time_s":       pair[0],
				"bar_position": int(math.Round(pair[1])),
			})
		}
	}

	formattedKey := formatSunoMusicalKey(keyResp.Key)
	bpm := deriveBPMFromDownbeats(dbResp.Downbeats)
	timeSig := deriveTimeSignatureFromDownbeats(dbResp.Downbeats)

	var durationS float64
	if clip, ferr := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID); ferr == nil && clip != nil {
		_, _, durationS = parseStudioClipMeta(clip.Metadata)
	}

	outStatus := "unavailable"
	if (keyOK && isRunning(keyResp.State)) || (dbOK && isRunning(dbResp.State)) {
		outStatus = "processing"
	} else if formattedKey != "" || len(beats) > 0 {
		outStatus = "complete"
	}

	payload := map[string]any{
		"audio_id": clipID,
		"status":   outStatus,
		"beats":    beats,
		"labels":   []any{},
		"sections": []any{},
		"terms":    []string{},
	}
	if bpm > 0 {
		payload["bpm"] = bpm
	}
	if durationS > 0 {
		payload["duration_s"] = durationS
	}
	if formattedKey != "" {
		payload["key"] = formattedKey
	}
	if timeSig != "" {
		payload["time_signature"] = timeSig
	}
	return v0JSONResponse(http.StatusOK, payload), nil
}

func formatSunoMusicalKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	return strings.ReplaceAll(s, "_", " ")
}

func deriveBPMFromDownbeats(downbeats [][]float64) float64 {
	if len(downbeats) < 2 {
		return 0
	}
	dts := make([]float64, 0, len(downbeats)-1)
	for i := 1; i < len(downbeats); i++ {
		if len(downbeats[i]) < 1 || len(downbeats[i-1]) < 1 {
			continue
		}
		dt := downbeats[i][0] - downbeats[i-1][0]
		if dt > 0.1 && dt < 5.0 {
			dts = append(dts, dt)
		}
	}
	if len(dts) == 0 {
		return 0
	}
	sort.Float64s(dts)
	median := dts[len(dts)/2]
	return math.Round((60.0/median)*100) / 100
}

func deriveTimeSignatureFromDownbeats(downbeats [][]float64) string {
	if len(downbeats) < 2 {
		return ""
	}
	counts := make(map[int]int)
	var curMax int
	for _, pair := range downbeats {
		if len(pair) < 2 {
			continue
		}
		pos := int(math.Round(pair[1]))
		if pos == 1 && curMax > 0 {
			counts[curMax]++
			curMax = 1
			continue
		}
		if pos > curMax {
			curMax = pos
		}
	}
	if curMax > 0 && len(counts) == 0 {
		counts[curMax]++
	}
	bestBeats, bestFreq := 0, 0
	for beatsPerBar, freq := range counts {
		if beatsPerBar >= 2 && beatsPerBar <= 12 && (freq > bestFreq || (freq == bestFreq && beatsPerBar > bestBeats)) {
			bestBeats = beatsPerBar
			bestFreq = freq
		}
	}
	if bestBeats == 0 {
		return ""
	}
	return fmt.Sprintf("%d/4", bestBeats)
}
