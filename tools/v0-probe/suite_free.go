package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func buildFreeStaticCases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "free", Name: "auth_missing_and_invalid", Endpoint: "POST /v0/lyrics (401)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				empty := ""
				r1, err := c.do(ctx, http.MethodPost, "/v0/lyrics", map[string]any{"prompt": "rain"}, &empty)
				if err != nil {
					return "", err
				}
				if r1.Status != http.StatusUnauthorized {
					return "", fmt.Errorf("missing key HTTP %d; want 401 (%s)", r1.Status, compactBody(r1.Body))
				}
				if err := checkErrorShape(r1.Body, ""); err != nil {
					return "", err
				}
				bad := "sk-suno-invalid-probe-key-000000"
				r2, err := c.do(ctx, http.MethodPost, "/v0/lyrics", map[string]any{"prompt": "rain"}, &bad)
				if err != nil {
					return "", err
				}
				if r2.Status != http.StatusUnauthorized {
					return "", fmt.Errorf("invalid key HTTP %d; want 401 (%s)", r2.Status, compactBody(r2.Body))
				}
				return "missing=401, invalid=401", nil
			},
		},
		{
			Suite: "free", Name: "blocked_personal_routes", Endpoint: "GET/PATCH /v0/{me,voices,library,...}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				blocked := []struct{ method, path string }{
					{http.MethodGet, "/v0/me"},
					{http.MethodGet, "/v0/account/usage"},
					{http.MethodGet, "/v0/voices"},
					{http.MethodGet, "/v0/library"},
					{http.MethodPatch, "/v0/audio/00000000-0000-4000-8000-000000000000"},
				}
				for _, b := range blocked {
					resp, err := c.do(ctx, b.method, b.path, nil, nil)
					if err != nil {
						return "", fmt.Errorf("%s %s: %w", b.method, b.path, err)
					}
					if resp.Status != http.StatusNotFound && resp.Status != http.StatusMethodNotAllowed {
						return "", fmt.Errorf("%s %s returned HTTP %d; want 404/405 (%s)", b.method, b.path, resp.Status, compactBody(resp.Body))
					}
				}
				return fmt.Sprintf("all %d blocked routes refused", len(blocked)), nil
			},
		},
		{
			Suite: "free", Name: "validation_errors", Endpoint: "POST /v0/{audio,lyrics,styles,download} (400)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				checks := []struct {
					label string
					path  string
					body  map[string]any
				}{
					{"audio_mixed_mode", "/v0/audio", map[string]any{"description": "happy song", "lyrics": "[Verse]\nhello"}},
					{"audio_duration_strict", "/v0/audio", map[string]any{"description": "happy song", "duration": 30, "duration_strict": true}},
					{"audio_duration_guidance", "/v0/audio", map[string]any{"description": "happy song", "duration": 30, "duration_guidance": true}},
					{"audio_bad_vocal_gender", "/v0/audio", map[string]any{"description": "happy song", "vocal_gender": "woman"}},
					{"audio_bad_controls_weirdness", "/v0/audio", map[string]any{"description": "happy song", "controls": map[string]any{"weirdness": 1.5}}},
					{"audio_bad_controls_variety", "/v0/audio", map[string]any{"description": "happy song", "controls": map[string]any{"variety": 5}}},
					{"cover_negative_duration", "/v0/audio/00000000-0000-4000-8000-000000000000/covers", map[string]any{"style": "jazz", "duration": -5}},
					{"cover_bad_vocal_gender", "/v0/audio/00000000-0000-4000-8000-000000000000/covers", map[string]any{"style": "jazz", "vocal_gender": "woman"}},
					{"vocals_bad_range", "/v0/audio/00000000-0000-4000-8000-000000000000/vocals", map[string]any{"lyrics": "[Verse]\nhello", "start_s": 20, "end_s": 10}},
					{"instrumental_bad_range", "/v0/audio/00000000-0000-4000-8000-000000000000/instrumental", map[string]any{"style": "ambient piano", "start_s": 20, "end_s": 10}},
					{"voice_from_audio_empty", "/v0/voices/from-audio", map[string]any{"audio_id": "   ", "name": ""}},
					{"voice_from_audio_bad_range", "/v0/voices/from-audio", map[string]any{"audio_id": "00000000-0000-4000-8000-000000000000", "name": "Singer", "vocal_start_s": 20, "vocal_end_s": 5}},
					{"speech_bad_controls_variety", "/v0/speech", map[string]any{"script": "hello", "controls": map[string]any{"variety": -1}}},
					{"lyrics_empty_prompt", "/v0/lyrics", map[string]any{"prompt": "   "}},
					{"styles_empty", "/v0/styles/upsample", map[string]any{"style": "   "}},
					{"download_bad_format", "/v0/audio/00000000-0000-4000-8000-000000000000/download", map[string]any{"format": "flac"}},
				}
				for _, ck := range checks {
					resp, err := c.do(ctx, http.MethodPost, ck.path, ck.body, nil)
					if err != nil {
						return "", fmt.Errorf("%s: %w", ck.label, err)
					}
					if resp.Status != http.StatusBadRequest {
						return "", fmt.Errorf("%s returned HTTP %d; want 400 (%s)", ck.label, resp.Status, compactBody(resp.Body))
					}
					if err := checkErrorShape(resp.Body, "invalid_request"); err != nil {
						return "", fmt.Errorf("%s: %w", ck.label, err)
					}
				}
				return fmt.Sprintf("%d/400 invalid_request checks passed", len(checks)), nil
			},
		},
		{
			Suite: "free", Name: "lyrics_en_and_zh", Endpoint: "POST /v0/lyrics",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				for _, tc := range []map[string]any{
					{"prompt": "midnight coffee in rainy Tokyo", "style": "lo-fi indie pop", "gen_type": "full"},
					{"prompt": "夏夜海边篝火与吉他", "style": "民谣, 温暖"},
				} {
					resp, err := c.do(ctx, http.MethodPost, "/v0/lyrics", tc, nil)
					if err != nil {
						return "", err
					}
					if resp.Status != http.StatusOK {
						return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
					}
					var out struct {
						Title string `json:"title"`
						Text  string `json:"text"`
					}
					if err := json.Unmarshal(resp.Body, &out); err != nil {
						return "", err
					}
					if strings.TrimSpace(out.Title) == "" || strings.TrimSpace(out.Text) == "" {
						return "", fmt.Errorf("empty title/text: %s", compactBody(resp.Body))
					}
				}
				return "EN + ZH lyrics generated (0 credits)", nil
			},
		},
		{
			Suite: "free", Name: "style_upsample_en_and_zh", Endpoint: "POST /v0/styles/upsample",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				var samples []string
				for _, tc := range []map[string]any{
					{"style": "city pop, synth", "guidance": "late night neon rain", "instrumental": true},
					{"style": "国风电音, 古筝, 热血"},
				} {
					resp, err := c.do(ctx, http.MethodPost, "/v0/styles/upsample", tc, nil)
					if err != nil {
						return "", err
					}
					if resp.Status != http.StatusOK {
						return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
					}
					var out struct {
						Style string `json:"style"`
					}
					if err := json.Unmarshal(resp.Body, &out); err != nil {
						return "", err
					}
					if strings.TrimSpace(out.Style) == "" {
						return "", fmt.Errorf("empty upsampled style: %s", compactBody(resp.Body))
					}
					samples = append(samples, fmt.Sprintf("%d chars", len([]rune(out.Style))))
				}
				return "EN+guidance & ZH upsampled (" + strings.Join(samples, ", ") + ")", nil
			},
		},
		{
			Suite: "free", Name: "file_validation_errors", Endpoint: "POST /v0/files + /v0/{audio,midi}/uploads + /v0/voices (400/404/409)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				const missingID = "00000000-0000-4000-8000-000000000000"
				n := 0
				for _, ck := range []struct {
					label string
					body  map[string]any
				}{
					{"file_neither_upload_nor_link", map[string]any{}},
					{"file_base64_in_json", map[string]any{"file": "aGVsbG8=", "filename": "a.wav"}},
					{"file_url_not_http", map[string]any{"file_url": "ftp://example.com/a.mp3"}},
					{"file_url_with_credentials", map[string]any{"file_url": "https://user:pass@example.com/a.mp3"}},
				} {
					resp, err := c.do(ctx, http.MethodPost, "/v0/files", ck.body, nil)
					if err != nil {
						return "", fmt.Errorf("%s: %w", ck.label, err)
					}
					if err := expectError(resp, http.StatusBadRequest, "invalid_request"); err != nil {
						return "", fmt.Errorf("%s: %w", ck.label, err)
					}
					n++
				}
				resp, err := c.doMultipart(ctx, "/v0/files", "file", "empty.wav", nil, nil)
				if err != nil {
					return "", err
				}
				if err := expectError(resp, http.StatusBadRequest, "invalid_request"); err != nil {
					return "", fmt.Errorf("file_empty_multipart: %w", err)
				}
				n++

				// A link still downloading, or one that failed, is not ready.
				pending, err := c.do(ctx, http.MethodPost, "/v0/files", map[string]any{"file_url": "https://example.com/suno2api-probe-missing.mp3"}, nil)
				if err != nil {
					return "", err
				}
				waiting, err := decodeFileResp(pending)
				if err != nil {
					return "", err
				}
				defer c.dropFile(waiting.ID)

				// The MIDI route picks an account (it needs v6-wild) before it
				// looks at the file, so a pool without one answers that first.
				var skipped []string
				for _, ck := range []struct {
					label, path string
					body        map[string]any
					status      int
					code        string
				}{
					{"audio_upload_no_file_id", "/v0/audio/uploads", map[string]any{"title": "x"}, http.StatusBadRequest, "invalid_request"},
					{"audio_upload_both_file_id_and_url", "/v0/audio/uploads", map[string]any{"file_id": missingID, "file_url": "https://example.com/a.mp3"}, http.StatusBadRequest, "invalid_request"},
					{"audio_upload_bad_file_url", "/v0/audio/uploads", map[string]any{"file_url": "ftp://example.com/a.mp3"}, http.StatusBadRequest, "invalid_request"},
					{"audio_upload_unknown_file", "/v0/audio/uploads", map[string]any{"file_id": missingID}, http.StatusNotFound, "file_not_found"},
					{"audio_upload_file_not_ready", "/v0/audio/uploads", map[string]any{"file_id": waiting.ID}, http.StatusConflict, "file_not_ready"},
					{"midi_upload_no_file_id", "/v0/midi/uploads", map[string]any{}, http.StatusBadRequest, "invalid_request"},
					{"midi_upload_both_file_id_and_url", "/v0/midi/uploads", map[string]any{"file_id": missingID, "file_url": "https://example.com/a.mid"}, http.StatusBadRequest, "invalid_request"},
					{"midi_upload_unknown_file", "/v0/midi/uploads", map[string]any{"file_id": missingID}, http.StatusNotFound, "file_not_found"},
					{"midi_upload_file_not_ready", "/v0/midi/uploads", map[string]any{"file_id": waiting.ID}, http.StatusConflict, "file_not_ready"},
					{"voice_create_no_file_id", "/v0/voices", map[string]any{"verification_file_id": missingID, "phrase_id": "p1", "name": "Probe"}, http.StatusBadRequest, "invalid_request"},
					{"voice_create_both_source_id_and_url", "/v0/voices", map[string]any{"file_id": missingID, "file_url": "https://example.com/s.wav", "verification_file_id": missingID, "phrase_id": "p1", "name": "Probe"}, http.StatusBadRequest, "invalid_request"},
					{"voice_create_no_verification_file_id", "/v0/voices", map[string]any{"file_id": missingID, "phrase_id": "p1", "name": "Probe"}, http.StatusBadRequest, "invalid_request"},
					{"voice_create_both_ver_id_and_url", "/v0/voices", map[string]any{"file_id": missingID, "verification_file_id": missingID, "verification_file_url": "https://example.com/v.wav", "phrase_id": "p1", "name": "Probe"}, http.StatusBadRequest, "invalid_request"},
					{"voice_create_no_phrase_id", "/v0/voices", map[string]any{"file_id": missingID, "verification_file_id": missingID, "name": "Probe"}, http.StatusBadRequest, "invalid_request"},
					{"voice_create_bad_range", "/v0/voices", map[string]any{"file_id": missingID, "verification_file_id": missingID, "phrase_id": "p1", "name": "Probe", "vocal_start_s": 20, "vocal_end_s": 5}, http.StatusBadRequest, "invalid_request"},
				} {
					resp, err := c.do(ctx, http.MethodPost, ck.path, ck.body, nil)
					if err != nil {
						return "", fmt.Errorf("%s: %w", ck.label, err)
					}
					if ck.path == "/v0/midi/uploads" && ck.status != http.StatusBadRequest && expectError(resp, http.StatusServiceUnavailable, "no_eligible_account") == nil {
						skipped = append(skipped, ck.label)
						continue
					}
					if err := expectError(resp, ck.status, ck.code); err != nil {
						return "", fmt.Errorf("%s: %w", ck.label, err)
					}
					n++
				}
				if err := c.deleteFile(ctx, waiting.ID); err != nil {
					return "", err
				}
				detail := fmt.Sprintf("%d refusals checked, pending file deleted", n)
				if len(skipped) > 0 {
					detail += "; no v6-wild account, skipped " + strings.Join(skipped, ", ")
				}
				return detail, nil
			},
		},
		{
			Suite: "free", Name: "file_from_url", Endpoint: "POST /v0/files {file_url} + GET + DELETE /v0/files/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.fileURL == "" {
					return "", errSkipCase("set SUNO2API_PROBE_FILE_URL (or --file-url) to a public http(s) link")
				}
				resp, err := c.do(ctx, http.MethodPost, "/v0/files", map[string]any{"file_url": st.fileURL}, nil)
				if err != nil {
					return "", err
				}
				f, err := decodeFileResp(resp)
				if err != nil {
					return "", err
				}
				defer c.dropFile(f.ID)
				if f.Status != "processing" && f.Status != "ready" {
					return "", fmt.Errorf("file_url file status=%s; want processing or ready", f.Status)
				}
				ready, err := c.waitFileReady(ctx, f.ID, 11*time.Minute)
				if err != nil {
					return "", err
				}
				if ready.Size <= 0 {
					return "", fmt.Errorf("file_url file is ready with size %d", ready.Size)
				}
				if err := c.deleteFile(ctx, f.ID); err != nil {
					return "", err
				}
				return fmt.Sprintf("file=%s size=%d filename=%q (deleted)", f.ID[:8], ready.Size, ready.Filename), nil
			},
		},
		{
			Suite: "free", Name: "audio_upload_multipart", Endpoint: "POST /v0/files (multipart) + POST /v0/audio/uploads",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				wav := makeSyntheticWAV(4.0)
				f, err := c.uploadFile(ctx, "probe-tone.wav", wav)
				if err != nil {
					return "", err
				}
				defer c.dropFile(f.ID)
				if f.Status != "ready" || f.Filename != "probe-tone.wav" || f.Size != int64(len(wav)) {
					return "", fmt.Errorf("multipart file status=%s filename=%q size=%d; want ready, probe-tone.wav, %d", f.Status, f.Filename, f.Size, len(wav))
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/uploads", map[string]any{
					"file_id": f.ID,
					"title":   "Probe Multipart Upload",
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].ID == "" {
					return "", fmt.Errorf("upload task %s returned no clip", task.ID)
				}
				st.uploadedClipID = task.Clips[0].ID
				if err := c.deleteFile(ctx, f.ID); err != nil {
					return "", err
				}
				return "file=" + f.ID[:8] + " clip_id=" + st.uploadedClipID + " title=" + task.Clips[0].Title + " (file deleted)", nil
			},
		},
		{
			Suite: "free", Name: "file_upload_large", Endpoint: "POST /v0/files (multipart, 33 MiB) + DELETE /v0/files/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				// Past the 32 MiB a /v0/ JSON body may be: a file streams
				// through the gateway into storage, up to 80 MiB.
				data := make([]byte, 33<<20)
				f, err := c.uploadFileWithTimeout(ctx, max(c.timeout, 5*time.Minute), "probe-large.bin", data)
				if err != nil {
					return "", err
				}
				defer c.dropFile(f.ID)
				if f.Status != "ready" || f.Size != int64(len(data)) {
					return "", fmt.Errorf("large file status=%s size=%d; want ready, %d", f.Status, f.Size, len(data))
				}
				if err := c.deleteFile(ctx, f.ID); err != nil {
					return "", err
				}
				return fmt.Sprintf("file=%s size=%d (deleted)", f.ID[:8], f.Size), nil
			},
		},
		{
			Suite: "free", Name: "midi_upload", Endpoint: "POST /v0/files (multipart) + POST /v0/midi/uploads",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				mid := makeSyntheticMIDI()
				f, err := c.uploadFile(ctx, "probe.mid", mid)
				if err != nil {
					return "", err
				}
				defer c.dropFile(f.ID)
				if f.Status != "ready" || f.Size != int64(len(mid)) {
					return "", fmt.Errorf("midi file status=%s size=%d; want ready, %d", f.Status, f.Size, len(mid))
				}
				resp, err := c.do(ctx, http.MethodPost, "/v0/midi/uploads", map[string]any{"file_id": f.ID}, nil)
				if err != nil {
					return "", err
				}
				if expectError(resp, http.StatusServiceUnavailable, "no_eligible_account") == nil {
					if err := c.deleteFile(ctx, f.ID); err != nil {
						return "", err
					}
					return "", errSkipCase("no account with v6-wild for MIDI uploads (file stored, checked and deleted)")
				}
				if resp.Status != http.StatusOK && resp.Status != http.StatusCreated && resp.Status != http.StatusAccepted {
					return "", fmt.Errorf("POST /v0/midi/uploads HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var sub v0SubmissionResp
				if err := json.Unmarshal(resp.Body, &sub); err != nil || sub.effectiveID() == "" {
					return "", fmt.Errorf("bad midi upload receipt: %s", compactBody(resp.Body))
				}
				task, err := c.pollTask(ctx, sub.effectiveID(), st.taskTimeout)
				if err != nil {
					return "", err
				}
				if task.MIDIUpload == nil || task.MIDIUpload.MIDIUploadID == "" {
					return "", fmt.Errorf("midi upload task %s missing midi_upload_id", task.ID)
				}
				st.uploadedMIDIID = task.MIDIUpload.MIDIUploadID
				if err := c.deleteFile(ctx, f.ID); err != nil {
					return "", err
				}
				return "file=" + f.ID[:8] + " midi_upload_id=" + st.uploadedMIDIID + " (file deleted)", nil
			},
		},
		{
			Suite: "free", Name: "download_missing_wav_404", Endpoint: "POST /v0/audio/{missing}/download (wav)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				const missingID = "00000000-0000-4000-8000-000000000000"
				deadline := time.Now().Add(30 * time.Second)
				for {
					resp, err := c.do(ctx, http.MethodPost, "/v0/audio/"+missingID+"/download", map[string]any{
						"format":  "wav",
						"confirm": true,
					}, nil)
					if err != nil {
						return "", err
					}
					if resp.Status == http.StatusNotFound {
						if err := checkErrorShape(resp.Body, "not_found"); err != nil {
							return "", err
						}
						return "async 404 not_found verified", nil
					}
					if resp.Status != http.StatusOK {
						return "", fmt.Errorf("unexpected HTTP %d: %s", resp.Status, compactBody(resp.Body))
					}
					var dl v0DownloadResp
					if err := json.Unmarshal(resp.Body, &dl); err != nil || dl.Status != "processing" {
						return "", fmt.Errorf("expected processing then 404, got: %s", compactBody(resp.Body))
					}
					if time.Now().After(deadline) {
						return "", fmt.Errorf("timed out waiting for 404 on missing clip")
					}
					time.Sleep(1500 * time.Millisecond)
				}
			},
		},
		{
			Suite: "free", Name: "download_missing_mp3_404", Endpoint: "POST /v0/audio/{missing}/download (mp3)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				const missingID = "00000000-0000-4000-8000-000000000000"
				deadline := time.Now().Add(30 * time.Second)
				for {
					resp, err := c.do(ctx, http.MethodPost, "/v0/audio/"+missingID+"/download", map[string]any{
						"format":  "mp3",
						"confirm": true,
					}, nil)
					if err != nil {
						return "", err
					}
					if resp.Status == http.StatusNotFound {
						if err := checkErrorShape(resp.Body, "not_found"); err != nil {
							return "", err
						}
						return "async 404 not_found verified", nil
					}
					if resp.Status != http.StatusOK {
						return "", fmt.Errorf("unexpected HTTP %d: %s", resp.Status, compactBody(resp.Body))
					}
					var dl v0DownloadResp
					if err := json.Unmarshal(resp.Body, &dl); err != nil || dl.Status != "processing" {
						return "", fmt.Errorf("expected processing then 404, got: %s", compactBody(resp.Body))
					}
					if time.Now().After(deadline) {
						return "", fmt.Errorf("timed out waiting for 404 on missing clip mp3")
					}
					time.Sleep(1500 * time.Millisecond)
				}
			},
		},
	}
}

func buildFreeReadOnlyCases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "free", Name: "audio_get", Endpoint: "GET /v0/audio/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no --clip-id and core suite did not run")
				}
				resp, err := c.do(ctx, http.MethodGet, "/v0/audio/"+clipID, nil, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var clip v0ClipResp
				if err := json.Unmarshal(resp.Body, &clip); err != nil {
					return "", err
				}
				if clip.ID != clipID || clip.Status != "complete" || clip.AudioURL == nil || *clip.AudioURL == "" {
					return "", fmt.Errorf("clip not ready: id=%s status=%s audio_url=%v", clip.ID, clip.Status, clip.AudioURL)
				}
				mediaInfo, err := c.verifyAudioURL(ctx, *clip.AudioURL)
				if err != nil {
					return "", fmt.Errorf("audio_url check: %w", err)
				}
				return fmt.Sprintf("clip=%s %s", clipID[:8], mediaInfo), nil
			},
		},
		{
			Suite: "free", Name: "audio_analysis", Endpoint: "GET /v0/audio/{id}/analysis",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no --clip-id and core suite did not run")
				}
				resp, err := c.do(ctx, http.MethodGet, "/v0/audio/"+clipID+"/analysis", nil, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var out struct {
					AudioID string   `json:"audio_id"`
					Status  string   `json:"status"`
					BPM     *float64 `json:"bpm"`
					Key     *string  `json:"key"`
					Beats   []any    `json:"beats"`
				}
				if err := json.Unmarshal(resp.Body, &out); err != nil {
					return "", err
				}
				if out.AudioID != clipID || out.Status == "" {
					return "", fmt.Errorf("invalid analysis payload: %s", compactBody(resp.Body))
				}
				bpmStr := "nil"
				if out.BPM != nil {
					bpmStr = fmt.Sprintf("%.1f", *out.BPM)
				}
				keyStr := "nil"
				if out.Key != nil {
					keyStr = *out.Key
				}
				return fmt.Sprintf("status=%s bpm=%s key=%s beats=%d", out.Status, bpmStr, keyStr, len(out.Beats)), nil
			},
		},
		{
			Suite: "free", Name: "audio_lyrics_alignment", Endpoint: "GET /v0/audio/{id}/lyrics-alignment",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no --clip-id and core suite did not run")
				}
				resp, err := c.do(ctx, http.MethodGet, "/v0/audio/"+clipID+"/lyrics-alignment", nil, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var out struct {
					AudioID string `json:"audio_id"`
					Status  string `json:"status"`
					Words   []any  `json:"words"`
				}
				if err := json.Unmarshal(resp.Body, &out); err != nil {
					return "", err
				}
				if out.AudioID != clipID || out.Status == "" {
					return "", fmt.Errorf("invalid alignment payload: %s", compactBody(resp.Body))
				}
				return fmt.Sprintf("status=%s words=%d", out.Status, len(out.Words)), nil
			},
		},
		{
			Suite: "free", Name: "audio_waveform", Endpoint: "GET /v0/audio/{id}/waveform",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no --clip-id and core suite did not run")
				}
				resp, err := c.do(ctx, http.MethodGet, "/v0/audio/"+clipID+"/waveform", nil, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var out struct {
					AudioID  string    `json:"audio_id"`
					Status   string    `json:"status"`
					Waveform []float64 `json:"waveform"`
				}
				if err := json.Unmarshal(resp.Body, &out); err != nil {
					return "", err
				}
				if out.AudioID != clipID || out.Status != "complete" || len(out.Waveform) == 0 {
					return "", fmt.Errorf("unexpected waveform response: status=%s len=%d", out.Status, len(out.Waveform))
				}
				return fmt.Sprintf("status=%s points=%d", out.Status, len(out.Waveform)), nil
			},
		},
		{
			Suite: "free", Name: "download_mp3_and_wav_preview", Endpoint: "POST /v0/audio/{id}/download (mp3/m4a/wav)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no --clip-id and core suite did not run")
				}
				// 1. Unconfirmed mp3 -> requires_credit (format=mp3)
				rPrev, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "mp3"}, nil)
				if err != nil {
					return "", err
				}
				var dlPrev v0DownloadResp
				if rPrev.Status != http.StatusOK || json.Unmarshal(rPrev.Body, &dlPrev) != nil || dlPrev.Status != "requires_credit" || dlPrev.Format != "mp3" {
					return "", fmt.Errorf("unconfirmed mp3 = HTTP %d %s; want requires_credit(mp3)", rPrev.Status, compactBody(rPrev.Body))
				}
				// 2. Confirmed mp3 -> poll processing -> ok + true MP3 magic + cache hit
				mp3Info, mp3FirstMs, mp3CacheMs, err := pollMP3Download(ctx, c, clipID, 90*time.Second)
				if err != nil {
					return "", fmt.Errorf("confirmed mp3: %w", err)
				}
				// 3. Unconfirmed m4a -> requires_credit (format=m4a)
				rM4APrev, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "m4a"}, nil)
				if err != nil {
					return "", err
				}
				var dlM4APrev v0DownloadResp
				if rM4APrev.Status != http.StatusOK || json.Unmarshal(rM4APrev.Body, &dlM4APrev) != nil || dlM4APrev.Status != "requires_credit" || dlM4APrev.Format != "m4a" {
					return "", fmt.Errorf("unconfirmed m4a = HTTP %d %s; want requires_credit(m4a)", rM4APrev.Status, compactBody(rM4APrev.Body))
				}
				// 4. Confirmed m4a -> poll processing (if any) -> ok with M4A/MP4 magic (or 422 unsupported_format if native clip is mp3)
				m4aSummary := ""
				m4aDeadline := time.Now().Add(30 * time.Second)
				for {
					rM4A, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "m4a", "confirm": true}, nil)
					if err != nil {
						return "", err
					}
					if rM4A.Status == http.StatusUnprocessableEntity {
						if err := checkErrorShape(rM4A.Body, "unsupported_format"); err != nil {
							return "", fmt.Errorf("m4a 422 check: %w", err)
						}
						m4aSummary = "422(native-mp3)"
						break
					}
					var dlM4A v0DownloadResp
					if rM4A.Status != http.StatusOK || json.Unmarshal(rM4A.Body, &dlM4A) != nil {
						return "", fmt.Errorf("confirmed m4a = HTTP %d %s; want ok/processing(m4a)", rM4A.Status, compactBody(rM4A.Body))
					}
					if dlM4A.Status == "processing" {
						if dlM4A.Format != "m4a" {
							return "", fmt.Errorf("confirmed m4a processing format = %q; want m4a (%s)", dlM4A.Format, compactBody(rM4A.Body))
						}
						if time.Now().After(m4aDeadline) {
							return "", fmt.Errorf("timed out waiting for m4a download after 30s")
						}
						select {
						case <-ctx.Done():
							return "", ctx.Err()
						case <-time.After(1500 * time.Millisecond):
						}
						continue
					}
					if dlM4A.Status != "ok" || dlM4A.Format != "m4a" || dlM4A.URL == nil {
						return "", fmt.Errorf("confirmed m4a = HTTP %d %s; want ok(m4a)", rM4A.Status, compactBody(rM4A.Body))
					}
					info, err := c.verifyAudioFormatURL(ctx, *dlM4A.URL, "m4a")
					if err != nil {
						return "", fmt.Errorf("m4a url fetch: %w", err)
					}
					m4aSummary = fmt.Sprintf("ok(%dms %s)", rM4A.Elapsed.Milliseconds(), info)
					break
				}
				// 5. Unconfirmed wav -> requires_credit (0 credits, format=wav)
				rWAVPrev, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "wav"}, nil)
				if err != nil {
					return "", err
				}
				var dlWAVPrev v0DownloadResp
				if rWAVPrev.Status != http.StatusOK || json.Unmarshal(rWAVPrev.Body, &dlWAVPrev) != nil || dlWAVPrev.Status != "requires_credit" || dlWAVPrev.Format != "wav" {
					return "", fmt.Errorf("unconfirmed wav = HTTP %d %s; want requires_credit(wav)", rWAVPrev.Status, compactBody(rWAVPrev.Body))
				}
				return fmt.Sprintf("mp3 ok (first=%dms cache=%dms %s), m4a=%s, wav preview=requires_credit", mp3FirstMs, mp3CacheMs, mp3Info, m4aSummary), nil
			},
		},
		{
			Suite: "free", Name: "download_external_mp3", Endpoint: "POST /v0/audio/{ext_id}/download (mp3 async)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.externalClipID == "" {
					return "", errSkipCase("no --external-clip-id supplied")
				}
				info, firstMs, cacheMs, err := pollMP3Download(ctx, c, st.externalClipID, 90*time.Second)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("ext=%s first=%dms cache=%dms %s", st.externalClipID[:8], firstMs, cacheMs, info), nil
			},
		},
		{
			Suite: "free", Name: "voice_get_readonly", Endpoint: "GET /v0/voices/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.voiceID == "" {
					return "", errSkipCase("no --voice-id supplied")
				}
				resp, err := c.do(ctx, http.MethodGet, "/v0/voices/"+st.voiceID, nil, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var out struct {
					ID     string `json:"id"`
					Name   string `json:"name"`
					Status string `json:"status"`
				}
				if err := json.Unmarshal(resp.Body, &out); err != nil {
					return "", err
				}
				if out.ID != st.voiceID || out.Status == "" {
					return "", fmt.Errorf("unexpected voice payload: %s", compactBody(resp.Body))
				}
				return fmt.Sprintf("name=%q status=%s", out.Name, out.Status), nil
			},
		},
	}
}
