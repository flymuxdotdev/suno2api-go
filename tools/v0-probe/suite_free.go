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
			Suite: "free", Name: "audio_upload_multipart", Endpoint: "POST /v0/audio/uploads",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				wav := makeSyntheticWAV(4.0)
				resp, err := c.doMultipart(ctx, "/v0/audio/uploads", "file", "probe-tone.wav", wav, map[string]string{
					"title": "Probe Multipart Upload",
				})
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK && resp.Status != http.StatusCreated {
					return "", fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var out v0SubmissionResp
				if err := json.Unmarshal(resp.Body, &out); err != nil {
					return "", err
				}
				if out.ID == "" {
					return "", fmt.Errorf("empty upload clip id: %s", compactBody(resp.Body))
				}
				st.uploadedClipID = out.ID
				return "clip_id=" + out.ID, nil
			},
		},
		{
			Suite: "free", Name: "audio_upload_session", Endpoint: "POST /v0/audio/upload-sessions + complete",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				resp, err := c.do(ctx, http.MethodPost, "/v0/audio/upload-sessions", map[string]any{
					"title": "Probe Session Upload",
				}, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK && resp.Status != http.StatusCreated {
					return "", fmt.Errorf("create session HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var sess struct {
					ID        string `json:"id"`
					UploadURL string `json:"upload_url"`
					ExpiresAt string `json:"expires_at"`
				}
				if err := json.Unmarshal(resp.Body, &sess); err != nil {
					return "", err
				}
				if sess.ID == "" || sess.UploadURL == "" {
					return "", fmt.Errorf("missing id/upload_url: %s", compactBody(resp.Body))
				}
				wav := makeSyntheticWAV(4.0)
				putResp, err := c.putRawURL(ctx, sess.UploadURL, "audio/wav", wav)
				if err != nil {
					return "", fmt.Errorf("PUT upload_url: %w", err)
				}
				if putResp.Status < 200 || putResp.Status >= 300 {
					return "", fmt.Errorf("PUT upload_url HTTP %d: %s", putResp.Status, compactBody(putResp.Body))
				}
				compResp, err := c.do(ctx, http.MethodPost, "/v0/audio/upload-sessions/"+sess.ID+"/complete", map[string]any{
					"title": "Probe Session Completed",
				}, nil)
				if err != nil {
					return "", err
				}
				if compResp.Status != http.StatusOK && compResp.Status != http.StatusCreated {
					return "", fmt.Errorf("complete HTTP %d: %s", compResp.Status, compactBody(compResp.Body))
				}
				var done v0SubmissionResp
				if err := json.Unmarshal(compResp.Body, &done); err != nil {
					return "", err
				}
				if done.ID == "" {
					return "", fmt.Errorf("empty completed clip id: %s", compactBody(compResp.Body))
				}
				return "session_clip_id=" + done.ID, nil
			},
		},
		{
			Suite: "free", Name: "midi_upload_session", Endpoint: "POST /v0/midi/uploads + complete",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				resp, err := c.do(ctx, http.MethodPost, "/v0/midi/uploads", map[string]any{
					"filename": "probe-melody.mid",
				}, nil)
				if err != nil {
					return "", err
				}
				if resp.Status != http.StatusOK && resp.Status != http.StatusCreated {
					return "", fmt.Errorf("create midi upload HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				var sess struct {
					MIDIUploadID string `json:"midi_upload_id"`
					UploadURL    string `json:"upload_url"`
					MaxBytes     int    `json:"max_bytes"`
				}
				if err := json.Unmarshal(resp.Body, &sess); err != nil {
					return "", err
				}
				if sess.MIDIUploadID == "" || sess.UploadURL == "" {
					return "", fmt.Errorf("missing midi_upload_id/upload_url: %s", compactBody(resp.Body))
				}
				mid := makeSyntheticMIDI()
				putResp, err := c.putRawURL(ctx, sess.UploadURL, "audio/midi", mid)
				if err != nil {
					return "", fmt.Errorf("PUT midi upload_url: %w", err)
				}
				if putResp.Status < 200 || putResp.Status >= 300 {
					return "", fmt.Errorf("PUT midi HTTP %d: %s", putResp.Status, compactBody(putResp.Body))
				}
				compResp, err := c.do(ctx, http.MethodPost, "/v0/midi/uploads/"+sess.MIDIUploadID+"/complete", map[string]any{}, nil)
				if err != nil {
					return "", err
				}
				if compResp.Status != http.StatusOK && compResp.Status != http.StatusCreated {
					return "", fmt.Errorf("complete midi HTTP %d: %s", compResp.Status, compactBody(compResp.Body))
				}
				var done struct {
					MIDIUploadID string `json:"midi_upload_id"`
				}
				if err := json.Unmarshal(compResp.Body, &done); err != nil {
					return "", err
				}
				if done.MIDIUploadID == "" {
					return "", fmt.Errorf("empty midi_upload_id: %s", compactBody(compResp.Body))
				}
				st.uploadedMIDIID = done.MIDIUploadID
				return "midi_upload_id=" + done.MIDIUploadID, nil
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
			Suite: "free", Name: "download_mp3_and_wav_preview", Endpoint: "POST /v0/audio/{id}/download (mp3/wav)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no --clip-id and core suite did not run")
				}
				// 1. Unconfirmed mp3 -> requires_credit
				rPrev, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "mp3"}, nil)
				if err != nil {
					return "", err
				}
				var dlPrev v0DownloadResp
				if rPrev.Status != http.StatusOK || json.Unmarshal(rPrev.Body, &dlPrev) != nil || dlPrev.Status != "requires_credit" {
					return "", fmt.Errorf("unconfirmed mp3 = HTTP %d %s; want requires_credit", rPrev.Status, compactBody(rPrev.Body))
				}
				// 2. Confirmed mp3 -> ok + reachable audio
				rOK, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "mp3", "confirm": true}, nil)
				if err != nil {
					return "", err
				}
				var dlOK v0DownloadResp
				if rOK.Status != http.StatusOK || json.Unmarshal(rOK.Body, &dlOK) != nil || dlOK.Status != "ok" || dlOK.URL == nil {
					return "", fmt.Errorf("confirmed mp3 = HTTP %d %s; want ok", rOK.Status, compactBody(rOK.Body))
				}
				mediaInfo, err := c.verifyAudioURL(ctx, *dlOK.URL)
				if err != nil {
					return "", fmt.Errorf("mp3 url fetch: %w", err)
				}
				// 3. Unconfirmed wav -> requires_credit (0 credits)
				rWAVPrev, err := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{"format": "wav"}, nil)
				if err != nil {
					return "", err
				}
				var dlWAVPrev v0DownloadResp
				if rWAVPrev.Status != http.StatusOK || json.Unmarshal(rWAVPrev.Body, &dlWAVPrev) != nil || dlWAVPrev.Status != "requires_credit" {
					return "", fmt.Errorf("unconfirmed wav = HTTP %d %s; want requires_credit", rWAVPrev.Status, compactBody(rWAVPrev.Body))
				}
				return fmt.Sprintf("mp3 ok (%s), wav preview=requires_credit", mediaInfo), nil
			},
		},
		{
			Suite: "free", Name: "download_external_mp3", Endpoint: "POST /v0/audio/{ext_id}/download (mp3)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.externalClipID == "" {
					return "", errSkipCase("no --external-clip-id supplied")
				}
				resp, err := c.do(ctx, http.MethodPost, "/v0/audio/"+st.externalClipID+"/download", map[string]any{
					"format":  "mp3",
					"confirm": true,
				}, nil)
				if err != nil {
					return "", err
				}
				var dl v0DownloadResp
				if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &dl) != nil || dl.Status != "ok" || dl.URL == nil {
					return "", fmt.Errorf("external mp3 HTTP %d: %s", resp.Status, compactBody(resp.Body))
				}
				mediaInfo, err := c.verifyAudioURL(ctx, *dl.URL)
				if err != nil {
					return "", fmt.Errorf("external mp3 url fetch: %w", err)
				}
				return fmt.Sprintf("ext=%s %s", st.externalClipID[:8], mediaInfo), nil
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
