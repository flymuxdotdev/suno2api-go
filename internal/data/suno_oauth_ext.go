package data

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

const (
	sunoStemModelMV = "chirp-v3-5-b"
	sunoStemTypeID  = 91
)

// --- Cluster-safe single-key Redis helpers (with in-memory test fallback) ---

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

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	stemTypeID := sunoStemTypeID
	// Stem splitting always targets Suno's dedicated stem model regardless of any
	// account-level generation model_mapping.
	genReq := buildBaseAndroidGenerate(biz.SunoUpstreamRequest{
		Account:       in.Account,
		ResolvedModel: sunoStemModelMV,
	}, sunoStemModelMV, "", "", true, captchaToken)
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
	status, raw, _, err := d.postGenerate(ctx, doer, in, genReq, &out)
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
	stems := buildV0StemsFromStudioClips(out.Clips)
	if len(stems) == 0 {
		return submitUnknownResponse("Suno accepted the stem split but returned no stems"), nil
	}
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":              groupID,
		"source_audio_id": clipID,
		"mode":            mode,
		"status":          aggregateStemGroupStatus(stems),
		"created_at":      nowStr,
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

// --- Audio Analysis (GET /api/gen/{id}/key + GET /api/gen/{id}/downbeats) ---

func (d *sunoOAuthDriver) handleGetAudioAnalysis(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyChain)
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
