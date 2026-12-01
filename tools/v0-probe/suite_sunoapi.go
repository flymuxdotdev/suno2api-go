package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Suno-API (/suno/*) wire types matching github.com/Suno-API/Suno-API and
// flymux/plugins/tasks/sunoapi/plugin.js + flymux/dto/suno.go.

type sunoAPIEnvelope struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type sunoAPITaskItem struct {
	TaskID     string          `json:"task_id"`
	Action     string          `json:"action"`
	Status     string          `json:"status"`
	FailReason string          `json:"fail_reason"`
	SubmitTime json.Number     `json:"submit_time"`
	StartTime  json.Number     `json:"start_time"`
	FinishTime json.Number     `json:"finish_time"`
	Progress   string          `json:"progress"`
	Data       json.RawMessage `json:"data"`
}

type sunoAPISong struct {
	ID                string          `json:"id"`
	VideoURL          string          `json:"video_url"`
	AudioURL          string          `json:"audio_url"`
	ImageURL          string          `json:"image_url"`
	ImageLargeURL     string          `json:"image_large_url"`
	MajorModelVersion string          `json:"major_model_version"`
	ModelName         string          `json:"model_name"`
	Status            string          `json:"status"`
	Title             string          `json:"title"`
	Text              string          `json:"text"`
	Metadata          sunoAPIMetadata `json:"metadata"`
}

type sunoAPIMetadata struct {
	Tags                 string `json:"tags"`
	Prompt               string `json:"prompt"`
	GPTDescriptionPrompt any    `json:"gpt_description_prompt"`
	AudioPromptID        any    `json:"audio_prompt_id"`
	Duration             any    `json:"duration"`
	ErrorType            any    `json:"error_type"`
	ErrorMessage         any    `json:"error_message"`
}

type sunoAPILyrics struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Text   string `json:"text"`
}

func buildSunoAPICases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "sunoapi", Name: "sunoapi_auth_and_errors", Endpoint: "POST /suno/submit/* + /suno/fetch (401/400/404)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				// 1. Missing Authorization -> 401 with Suno-API error envelope.
				empty := ""
				r, err := c.do(ctx, http.MethodPost, "/suno/submit/MUSIC", map[string]any{
					"gpt_description_prompt": "test",
				}, &empty)
				if err != nil {
					return "", err
				}
				if r.Status != http.StatusUnauthorized {
					return "", fmt.Errorf("missing auth HTTP %d; want 401 (%s)", r.Status, compactBody(r.Body))
				}
				if err := checkSunoAPIErrorEnvelope(r.Body); err != nil {
					return "", fmt.Errorf("missing auth envelope: %w", err)
				}

				// 2. Invalid Bearer token on /suno/fetch -> 401.
				bad := "sk-suno-invalid-key"
				r, err = c.do(ctx, http.MethodPost, "/suno/fetch", map[string]any{"ids": []string{}}, &bad)
				if err != nil {
					return "", err
				}
				if r.Status != http.StatusUnauthorized {
					return "", fmt.Errorf("invalid auth HTTP %d; want 401 (%s)", r.Status, compactBody(r.Body))
				}
				if err := checkSunoAPIErrorEnvelope(r.Body); err != nil {
					return "", fmt.Errorf("invalid auth envelope: %w", err)
				}

				// 3. Invalid action -> 400.
				r, err = c.do(ctx, http.MethodPost, "/suno/submit/INVALID", map[string]any{"prompt": "hi"}, nil)
				if err != nil {
					return "", err
				}
				if r.Status != http.StatusBadRequest {
					return "", fmt.Errorf("invalid action HTTP %d; want 400 (%s)", r.Status, compactBody(r.Body))
				}
				if err := checkSunoAPIErrorEnvelope(r.Body); err != nil {
					return "", fmt.Errorf("invalid action envelope: %w", err)
				}

				// 4. Empty prompt on LYRICS -> 400.
				r, err = c.do(ctx, http.MethodPost, "/suno/submit/LYRICS", map[string]any{"prompt": "   "}, nil)
				if err != nil {
					return "", err
				}
				if r.Status != http.StatusBadRequest {
					return "", fmt.Errorf("empty lyrics prompt HTTP %d; want 400 (%s)", r.Status, compactBody(r.Body))
				}
				if err := checkSunoAPIErrorEnvelope(r.Body); err != nil {
					return "", fmt.Errorf("empty lyrics envelope: %w", err)
				}

				// 5. GET /suno/fetch/{missing} -> 404.
				r, err = c.do(ctx, http.MethodGet, "/suno/fetch/00000000-0000-0000-0000-000000000000", nil, nil)
				if err != nil {
					return "", err
				}
				if r.Status != http.StatusNotFound {
					return "", fmt.Errorf("missing single fetch HTTP %d; want 404 (%s)", r.Status, compactBody(r.Body))
				}
				if err := checkSunoAPIErrorEnvelope(r.Body); err != nil {
					return "", fmt.Errorf("missing single fetch envelope: %w", err)
				}

				// 6. POST /suno/fetch with empty & unknown IDs -> 200 success + empty array.
				for _, ids := range [][]string{
					{},
					{"not-a-uuid", "00000000-0000-0000-0000-000000000000"},
				} {
					items, err := sunoAPIFetchBatch(ctx, c, ids)
					if err != nil {
						return "", fmt.Errorf("batch fetch %v: %w", ids, err)
					}
					if len(items) != 0 {
						return "", fmt.Errorf("batch fetch %v returned %d items; want 0", ids, len(items))
					}
				}

				// 7. POST /suno/fetch with 51 IDs -> 400.
				tooMany := make([]string, 51)
				for i := range tooMany {
					tooMany[i] = fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
				}
				r, err = c.do(ctx, http.MethodPost, "/suno/fetch", map[string]any{"ids": tooMany}, nil)
				if err != nil {
					return "", err
				}
				if r.Status != http.StatusBadRequest {
					return "", fmt.Errorf("51-id batch HTTP %d; want 400 (%s)", r.Status, compactBody(r.Body))
				}
				if err := checkSunoAPIErrorEnvelope(r.Body); err != nil {
					return "", fmt.Errorf("51-id batch envelope: %w", err)
				}

				return "auth(401), invalid action/lyrics/batch(400), missing(404), empty/unknown batch(200 []) verified", nil
			},
		},
		{
			Suite: "sunoapi", Name: "sunoapi_lyrics_submit_and_fetch", Endpoint: "POST /suno/submit/{LYRICS,lyrics} + /suno/fetch",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				// 1. Uppercase /suno/submit/LYRICS (exact flymux plugin call).
				t0 := time.Now()
				taskID, err := sunoAPISubmit(ctx, c, "LYRICS", map[string]any{
					"prompt":            "A warm acoustic folk song about autumn rain in Kyoto",
					"make_instrumental": false,
				})
				submitElapsed := time.Since(t0).Round(time.Millisecond)
				if err != nil {
					return "", fmt.Errorf("submit LYRICS: %w", err)
				}

				// 2. Poll via POST /suno/fetch until SUCCESS.
				polled, states, err := pollSunoAPITask(ctx, c, taskID, st.taskTimeout)
				if err != nil {
					return "", fmt.Errorf("poll LYRICS: %w", err)
				}
				lyr, err := validateSunoAPILyricsTask(polled, taskID)
				if err != nil {
					return "", fmt.Errorf("polled lyrics payload: %w", err)
				}

				// 3. Batch fetch via POST /suno/fetch (mixed with unknown ID to verify tolerance).
				// New API / flymux answer the whole batch with 404 task_not_found
				// when any id is unknown; fall back to the known id alone there.
				batchNote := "mixed-ids tolerated"
				items, err := sunoAPIFetchBatch(ctx, c, []string{taskID, "nonexistent-id"})
				if err != nil && strings.Contains(err.Error(), "task_not_found") {
					batchNote = "mixed-ids rejected (404), known id only"
					items, err = sunoAPIFetchBatch(ctx, c, []string{taskID})
				}
				if err != nil {
					return "", fmt.Errorf("batch fetch lyrics: %w", err)
				}
				if len(items) != 1 {
					return "", fmt.Errorf("batch fetch lyrics returned %d items; want 1", len(items))
				}
				if _, err := validateSunoAPILyricsTask(&items[0], taskID); err != nil {
					return "", fmt.Errorf("batch lyrics payload: %w", err)
				}

				// 4. Single fetch via GET /suno/fetch/{id}.
				one, err := sunoAPIFetchOne(ctx, c, taskID)
				if err != nil {
					return "", fmt.Errorf("single fetch lyrics: %w", err)
				}
				if _, err := validateSunoAPILyricsTask(one, taskID); err != nil {
					return "", fmt.Errorf("single fetch lyrics payload: %w", err)
				}

				// 5. Lowercase /suno/submit/lyrics (Suno-API Swagger path).
				taskID2, err := sunoAPISubmit(ctx, c, "lyrics", map[string]any{
					"prompt": "一首关于海边日落的轻快流行歌",
				})
				if err != nil {
					return "", fmt.Errorf("submit lowercase lyrics: %w", err)
				}
				polled2, states2, err := pollSunoAPITask(ctx, c, taskID2, st.taskTimeout)
				if err != nil {
					return "", fmt.Errorf("poll lowercase lyrics: %w", err)
				}
				lyr2, err := validateSunoAPILyricsTask(polled2, taskID2)
				if err != nil {
					return "", fmt.Errorf("lowercase lyrics payload: %w", err)
				}

				return fmt.Sprintf("LYRICS=%s submit=%s states=%s (%d chars, title=%q) + lyrics=%s states=%s (%d chars) batch=%s",
					shortProbeID(taskID), submitElapsed, strings.Join(states, "->"), len(lyr.Text), lyr.Title,
					shortProbeID(taskID2), strings.Join(states2, "->"), len(lyr2.Text), batchNote), nil
			},
		},
		{
			Suite: "sunoapi", Name: "sunoapi_music_flymux_default", Endpoint: "POST /suno/submit/MUSIC (mv=chirp-v3-0) + /suno/fetch",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				// Exact default payload sent by flymux/plugins/tasks/sunoapi/plugin.js:
				// validateAndNormalize sets make_instrumental=false and mv="chirp-v3-0" when unset.
				body := map[string]any{
					"gpt_description_prompt": "Upbeat acoustic lo-fi pop track about a sunny morning coffee walk",
					"mv":                     "chirp-v3-0",
					"make_instrumental":      false,
				}
				taskID, err := sunoAPISubmit(ctx, c, "MUSIC", body)
				if err != nil {
					return "", fmt.Errorf("submit flymux default (mv=chirp-v3-0): %w", err)
				}
				item, states, err := pollSunoAPITask(ctx, c, taskID, st.taskTimeout)
				if err != nil {
					return "", err
				}
				songs, mediaInfo, err := validateSunoAPIMusicTask(ctx, c, item, taskID, false)
				if err != nil {
					return "", err
				}
				// Verify GET /suno/fetch/{id} matches batch fetch.
				one, err := sunoAPIFetchOne(ctx, c, taskID)
				if err != nil {
					return "", fmt.Errorf("GET /suno/fetch/%s: %w", taskID, err)
				}
				if one.Status != "SUCCESS" || one.TaskID != taskID {
					return "", fmt.Errorf("GET /suno/fetch/%s returned status=%q task_id=%q", taskID, one.Status, one.TaskID)
				}
				if st.sunoAPIClipID == "" && len(songs) > 0 {
					st.sunoAPIClipID = songs[0].ID
					st.sunoAPITaskID = taskID
				}
				return fmt.Sprintf("task=%s states=%s clips=%d model=%q %s",
					shortProbeID(taskID), strings.Join(states, "->"), len(songs), songs[0].ModelName, mediaInfo), nil
			},
		},
		{
			Suite: "sunoapi", Name: "sunoapi_music_custom_lowercase", Endpoint: "POST /suno/submit/music (custom + negative_tags)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				mv := st.model
				if mv == "" {
					mv = "v6"
				}
				body := map[string]any{
					"title":             "Compat Probe Song",
					"tags":              "indie pop, warm electric guitar, mellow drums",
					"negative_tags":     "heavy metal, screaming",
					"prompt":            "[Verse]\nCity lights reflect across the harbor glass\nQuiet melodies drift softly as we pass\n[Chorus]\nSing into the midnight sky tonight\nEvery note is glowing warm and bright",
					"mv":                mv,
					"make_instrumental": false,
					"notify_hook":       "https://example.invalid/suno-webhook",
				}
				taskID, err := sunoAPISubmit(ctx, c, "music", body)
				if err != nil {
					return "", fmt.Errorf("submit custom music (mv=%s): %w", mv, err)
				}
				item, states, err := pollSunoAPITask(ctx, c, taskID, st.taskTimeout)
				if err != nil {
					return "", err
				}
				songs, mediaInfo, err := validateSunoAPIMusicTask(ctx, c, item, taskID, false)
				if err != nil {
					return "", err
				}
				if strings.TrimSpace(songs[0].Text) == "" && strings.TrimSpace(songs[0].Metadata.Prompt) == "" {
					return "", fmt.Errorf("custom clip %s missing both text and metadata.prompt", songs[0].ID)
				}
				if st.sunoAPIClipID == "" {
					st.sunoAPIClipID = songs[0].ID
					st.sunoAPITaskID = taskID
				}
				return fmt.Sprintf("task=%s states=%s clips=%d model=%q %s",
					shortProbeID(taskID), strings.Join(states, "->"), len(songs), songs[0].ModelName, mediaInfo), nil
			},
		},
		{
			Suite: "sunoapi", Name: "sunoapi_music_instrumental", Endpoint: "POST /suno/submit/MUSIC (make_instrumental=true)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				mv := st.model
				if mv == "" {
					mv = "v6-mini"
				}
				body := map[string]any{
					"title":             "Compat Instrumental",
					"tags":              "ambient piano, soft cinematic strings",
					"mv":                mv,
					"make_instrumental": true,
				}
				taskID, err := sunoAPISubmit(ctx, c, "MUSIC", body)
				if err != nil {
					return "", fmt.Errorf("submit instrumental (mv=%s): %w", mv, err)
				}
				item, states, err := pollSunoAPITask(ctx, c, taskID, st.taskTimeout)
				if err != nil {
					return "", err
				}
				songs, mediaInfo, err := validateSunoAPIMusicTask(ctx, c, item, taskID, true)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("task=%s states=%s clips=%d model=%q %s",
					shortProbeID(taskID), strings.Join(states, "->"), len(songs), songs[0].ModelName, mediaInfo), nil
			},
		},
		{
			Suite: "sunoapi", Name: "sunoapi_music_extend", Endpoint: "POST /suno/submit/MUSIC (continue_clip_id + continue_at)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.sunoAPIClipID
				if clipID == "" {
					clipID = st.primaryClipID()
				}
				if clipID == "" {
					return "", errSkipCase("no clip available for /suno/submit/MUSIC extend")
				}
				mv := st.model
				if mv == "" {
					mv = "v6"
				}
				body := map[string]any{
					"continue_clip_id":  clipID,
					"continue_at":       15.0,
					"task_id":           st.sunoAPITaskID,
					"title":             "Compat Extended Song",
					"tags":              "indie pop, warm electric guitar",
					"prompt":            "[Outro]\nFading gently as the morning starts to glow\nCarry on the rhythm soft and slow",
					"mv":                mv,
					"make_instrumental": false,
				}
				taskID, err := sunoAPISubmit(ctx, c, "MUSIC", body)
				if err != nil {
					return "", fmt.Errorf("submit extend (clip=%s, mv=%s): %w", clipID, mv, err)
				}
				item, states, err := pollSunoAPITask(ctx, c, taskID, st.taskTimeout)
				if err != nil {
					return "", err
				}
				songs, mediaInfo, err := validateSunoAPIMusicTask(ctx, c, item, taskID, false)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("task=%s src=%s states=%s clips=%d %s",
					shortProbeID(taskID), shortProbeID(clipID), strings.Join(states, "->"), len(songs), mediaInfo), nil
			},
		},
	}
}

func checkSunoAPIErrorEnvelope(body []byte) error {
	var env sunoAPIEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("non-JSON error body: %s", compactBody(body))
	}
	if strings.TrimSpace(env.Code) == "" || env.Code == "success" {
		return fmt.Errorf("unexpected error envelope code=%q (body=%s)", env.Code, compactBody(body))
	}
	if strings.TrimSpace(env.Message) == "" {
		return fmt.Errorf("error envelope missing message (body=%s)", compactBody(body))
	}
	return nil
}

func sunoAPISubmit(ctx context.Context, c *probeClient, action string, body map[string]any) (string, error) {
	resp, err := c.do(ctx, http.MethodPost, "/suno/submit/"+action, body, nil)
	if err != nil {
		return "", err
	}
	if resp.Status != http.StatusOK {
		return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
	}
	var env sunoAPIEnvelope
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		return "", fmt.Errorf("decode submit envelope: %w (body=%s)", err, compactBody(resp.Body))
	}
	if env.Code != "success" {
		return "", fmt.Errorf("submit code=%q message=%q", env.Code, env.Message)
	}
	var taskID string
	if err := json.Unmarshal(env.Data, &taskID); err != nil || strings.TrimSpace(taskID) == "" {
		return "", fmt.Errorf("submit data is not a non-empty task_id string: %s", compactBody(env.Data))
	}
	return taskID, nil
}

func sunoAPIFetchBatch(ctx context.Context, c *probeClient, ids []string) ([]sunoAPITaskItem, error) {
	resp, err := c.do(ctx, http.MethodPost, "/suno/fetch", map[string]any{"ids": ids}, nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
	}
	dec := json.NewDecoder(strings.NewReader(string(resp.Body)))
	dec.UseNumber()
	var env sunoAPIEnvelope
	if err := dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("decode batch envelope: %w (body=%s)", err, compactBody(resp.Body))
	}
	if env.Code != "success" {
		return nil, fmt.Errorf("batch code=%q message=%q", env.Code, env.Message)
	}
	decData := json.NewDecoder(strings.NewReader(string(env.Data)))
	decData.UseNumber()
	var items []sunoAPITaskItem
	if err := decData.Decode(&items); err != nil {
		return nil, fmt.Errorf("decode batch data array: %w (data=%s)", err, compactBody(env.Data))
	}
	return items, nil
}

func sunoAPIFetchOne(ctx context.Context, c *probeClient, taskID string) (*sunoAPITaskItem, error) {
	resp, err := c.do(ctx, http.MethodGet, "/suno/fetch/"+taskID, nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
	}
	dec := json.NewDecoder(strings.NewReader(string(resp.Body)))
	dec.UseNumber()
	var env sunoAPIEnvelope
	if err := dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("decode single envelope: %w (body=%s)", err, compactBody(resp.Body))
	}
	if env.Code != "success" {
		return nil, fmt.Errorf("single fetch code=%q message=%q", env.Code, env.Message)
	}
	decData := json.NewDecoder(strings.NewReader(string(env.Data)))
	decData.UseNumber()
	var item sunoAPITaskItem
	if err := decData.Decode(&item); err != nil {
		return nil, fmt.Errorf("decode single task data: %w (data=%s)", err, compactBody(env.Data))
	}
	return &item, nil
}

func pollSunoAPITask(ctx context.Context, c *probeClient, taskID string, timeout time.Duration) (*sunoAPITaskItem, []string, error) {
	deadline := time.Now().Add(timeout)
	interval := 2 * time.Second
	var states []string
	recordState := func(s string) {
		if len(states) == 0 || states[len(states)-1] != s {
			states = append(states, s)
		}
	}
	for {
		items, err := sunoAPIFetchBatch(ctx, c, []string{taskID})
		if err != nil {
			return nil, states, fmt.Errorf("poll /suno/fetch %s: %w", taskID, err)
		}
		if len(items) == 0 {
			return nil, states, fmt.Errorf("poll /suno/fetch %s returned 0 items", taskID)
		}
		item := items[0]
		recordState(item.Status)
		switch item.Status {
		case "SUCCESS":
			return &item, states, nil
		case "FAILURE", "UNKNOWN":
			return &item, states, fmt.Errorf("task %s ended with status=%s fail_reason=%q", taskID, item.Status, item.FailReason)
		}
		if time.Now().After(deadline) {
			return &item, states, fmt.Errorf("task %s timed out after %v (last status=%s progress=%s)", taskID, timeout, item.Status, item.Progress)
		}
		select {
		case <-ctx.Done():
			return &item, states, ctx.Err()
		case <-time.After(interval):
		}
		if interval < 4*time.Second {
			interval += 500 * time.Millisecond
		}
	}
}

func validateSunoAPITimestamps(item *sunoAPITaskItem) error {
	checkNum := func(name string, n json.Number) (int64, error) {
		raw := strings.TrimSpace(string(n))
		if raw == "" {
			return 0, fmt.Errorf("%s is empty", name)
		}
		v, err := n.Int64()
		if err != nil {
			f, ferr := n.Float64()
			if ferr != nil {
				return 0, fmt.Errorf("%s=%q is not a JSON number", name, raw)
			}
			v = int64(f)
		}
		if v <= 0 {
			return 0, fmt.Errorf("%s=%d; want > 0", name, v)
		}
		return v, nil
	}
	if _, err := checkNum("submit_time", item.SubmitTime); err != nil {
		return err
	}
	// New API / flymux fetch results carry no start_time; check it only when
	// the gateway returns one.
	if strings.TrimSpace(string(item.StartTime)) != "" {
		if _, err := checkNum("start_time", item.StartTime); err != nil {
			return err
		}
	}
	if _, err := checkNum("finish_time", item.FinishTime); err != nil {
		return err
	}
	return nil
}

func validateSunoAPILyricsTask(item *sunoAPITaskItem, wantTaskID string) (*sunoAPILyrics, error) {
	if item.TaskID != wantTaskID {
		return nil, fmt.Errorf("task_id=%q; want %q", item.TaskID, wantTaskID)
	}
	// Callers know the action they submitted, and gateways such as New API /
	// flymux omit it from fetch results, so only a present value is checked.
	if item.Action != "" && item.Action != "LYRICS" {
		return nil, fmt.Errorf("action=%q; want LYRICS", item.Action)
	}
	if item.Status != "SUCCESS" {
		return nil, fmt.Errorf("status=%q; want SUCCESS (fail_reason=%q)", item.Status, item.FailReason)
	}
	if item.Progress != "100%" {
		return nil, fmt.Errorf("progress=%q; want 100%%", item.Progress)
	}
	if err := validateSunoAPITimestamps(item); err != nil {
		return nil, err
	}
	var lyr sunoAPILyrics
	if err := json.Unmarshal(item.Data, &lyr); err != nil {
		return nil, fmt.Errorf("decode lyrics object: %w (data=%s)", err, compactBody(item.Data))
	}
	if strings.TrimSpace(lyr.ID) == "" || strings.TrimSpace(lyr.Text) == "" {
		return nil, fmt.Errorf("lyrics missing id/text: %+v", lyr)
	}
	if lyr.Status != "complete" {
		return nil, fmt.Errorf("lyrics.status=%q; want complete", lyr.Status)
	}
	return &lyr, nil
}

func validateSunoAPIMusicTask(ctx context.Context, c *probeClient, item *sunoAPITaskItem, wantTaskID string, instrumental bool) ([]sunoAPISong, string, error) {
	if item.TaskID != wantTaskID {
		return nil, "", fmt.Errorf("task_id=%q; want %q", item.TaskID, wantTaskID)
	}
	// Callers know the action they submitted, and gateways such as New API /
	// flymux omit it from fetch results, so only a present value is checked.
	if item.Action != "" && item.Action != "MUSIC" {
		return nil, "", fmt.Errorf("action=%q; want MUSIC", item.Action)
	}
	if item.Status != "SUCCESS" {
		return nil, "", fmt.Errorf("status=%q; want SUCCESS (fail_reason=%q)", item.Status, item.FailReason)
	}
	if item.Progress != "100%" {
		return nil, "", fmt.Errorf("progress=%q; want 100%%", item.Progress)
	}
	if err := validateSunoAPITimestamps(item); err != nil {
		return nil, "", err
	}
	var songs []sunoAPISong
	if err := json.Unmarshal(item.Data, &songs); err != nil {
		return nil, "", fmt.Errorf("decode songs array: %w (data=%s)", err, compactBody(item.Data))
	}
	if len(songs) == 0 {
		return nil, "", fmt.Errorf("completed MUSIC task has 0 clips")
	}
	first := songs[0]
	for i, s := range songs {
		if strings.TrimSpace(s.ID) == "" {
			return nil, "", fmt.Errorf("clip[%d] missing id", i)
		}
		if strings.TrimSpace(s.AudioURL) == "" {
			return nil, "", fmt.Errorf("clip[%d] (%s) missing audio_url", i, s.ID)
		}
		if s.Status != "complete" {
			return nil, "", fmt.Errorf("clip[%d] (%s) status=%q; want complete", i, s.ID, s.Status)
		}
		if !instrumental && strings.TrimSpace(s.Title) == "" {
			return nil, "", fmt.Errorf("clip[%d] (%s) missing title", i, s.ID)
		}
	}
	audioInfo, err := c.verifyAudioURL(ctx, first.AudioURL)
	if err != nil {
		return nil, "", fmt.Errorf("clip[0] audio_url: %w", err)
	}
	imgInfo := "no-cover"
	if strings.TrimSpace(first.ImageURL) != "" {
		imgInfo, err = c.verifyImageURL(ctx, first.ImageURL)
		if err != nil {
			return nil, "", fmt.Errorf("clip[0] image_url: %w", err)
		}
	}
	return songs, fmt.Sprintf("audio=%s cover=%s", audioInfo, imgInfo), nil
}

func shortProbeID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
