package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
)

func buildVoiceCases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "voice", Name: "voice_from_audio", Endpoint: "POST /v0/voices/from-audio + GET /v0/tasks/{id} + GET /v0/voices/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.vocalClipID
				if clipID == "" {
					clipID = st.primaryClipID()
				}
				if clipID == "" {
					return "", errSkipCase("no source vocal clip available (--clip-id or run core suite)")
				}
				task, err := submitAndPoll(ctx, c, "/v0/voices/from-audio", map[string]any{
					"audio_id":      clipID,
					"name":          "Probe Clip Voice",
					"description":   "Voice extracted by synthetic probe",
					"style":         "indie pop, warm vocal",
					"vocal_start_s": 0.0,
					"vocal_end_s":   30.0,
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if task.Voice == nil || task.Voice.ID == "" {
					return "", fmt.Errorf("voice_from_audio task %s missing voice result", task.ID)
				}
				if task.Voice.Source != "generated_clip" || task.Voice.Status != "ready" {
					return "", fmt.Errorf("unexpected voice result: source=%q status=%q", task.Voice.Source, task.Voice.Status)
				}
				if task.Voice.RootClipID == nil || *task.Voice.RootClipID != clipID {
					return "", fmt.Errorf("voice root_clip_id = %v; want %q", task.Voice.RootClipID, clipID)
				}
				// Verify immediate read-back via GET /v0/voices/{id}.
				resp, err := c.do(ctx, http.MethodGet, "/v0/voices/"+task.Voice.ID, nil, nil)
				if err != nil {
					return "", fmt.Errorf("GET /v0/voices/%s: %w", task.Voice.ID, err)
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("GET /v0/voices/%s HTTP %d: %s", task.Voice.ID, resp.Status, compactBody(resp.Body))
				}
				var got v0VoiceResp
				if err := json.Unmarshal(resp.Body, &got); err != nil {
					return "", fmt.Errorf("decode voice: %w", err)
				}
				if got.ID != task.Voice.ID || got.Source != "generated_clip" || got.Status != "ready" {
					return "", fmt.Errorf("GET /v0/voices/%s mismatch: %+v", task.Voice.ID, got)
				}
				// Feed the newly created voice downstream if --voice-id was not explicitly pinned.
				if st.voiceID == "" {
					st.voiceID = task.Voice.ID
				}
				return fmt.Sprintf("task=%s voice=%s source=%s root=%s", task.ID[:8], task.Voice.ID[:8], got.Source, clipID[:8]), nil
			},
		},
		{
			Suite: "voice", Name: "voice_from_audio_external_migrate", Endpoint: "POST /v0/voices/from-audio (ext_id migrate)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.externalClipID == "" {
					return "", errSkipCase("no --external-clip-id supplied")
				}
				task, err := submitAndPoll(ctx, c, "/v0/voices/from-audio", map[string]any{
					"audio_id":      st.externalClipID,
					"name":          "Probe External Clip Voice",
					"description":   "Voice extracted via cross-account migration probe",
					"style":         "indie pop, warm vocal",
					"vocal_start_s": 0.0,
					"vocal_end_s":   30.0,
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if task.Voice == nil || task.Voice.ID == "" {
					return "", fmt.Errorf("voice_from_audio_external task %s missing voice result", task.ID)
				}
				if task.Voice.Source != "generated_clip" || task.Voice.Status != "ready" {
					return "", fmt.Errorf("unexpected voice result: source=%q status=%q", task.Voice.Source, task.Voice.Status)
				}
				resp, err := c.do(ctx, http.MethodGet, "/v0/voices/"+task.Voice.ID, nil, nil)
				if err != nil {
					return "", fmt.Errorf("GET /v0/voices/%s: %w", task.Voice.ID, err)
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("GET /v0/voices/%s HTTP %d: %s", task.Voice.ID, resp.Status, compactBody(resp.Body))
				}
				var got v0VoiceResp
				if err := json.Unmarshal(resp.Body, &got); err != nil {
					return "", fmt.Errorf("decode voice: %w", err)
				}
				if got.ID != task.Voice.ID || got.Source != "generated_clip" || got.Status != "ready" {
					return "", fmt.Errorf("GET /v0/voices/%s mismatch: %+v", task.Voice.ID, got)
				}
				return fmt.Sprintf("ext=%s task=%s voice=%s source=%s", shortID(st.externalClipID), shortID(task.ID), shortID(task.Voice.ID), got.Source), nil
			},
		},
		{
			Suite: "voice", Name: "voice_get", Endpoint: "GET /v0/voices/{id}",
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
				var v struct {
					ID     string `json:"id"`
					Name   string `json:"name"`
					Status string `json:"status"`
				}
				if err := json.Unmarshal(resp.Body, &v); err != nil {
					return "", err
				}
				if v.ID != st.voiceID || v.Status != "ready" {
					return "", fmt.Errorf("voice not ready: id=%s status=%s", v.ID, v.Status)
				}
				return fmt.Sprintf("name=%q status=%s", v.Name, v.Status), nil
			},
		},
		{
			Suite: "voice", Name: "voice_create_audio", Endpoint: "POST /v0/audio (voice_id / vox)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.voiceID == "" {
					return "", errSkipCase("no --voice-id supplied")
				}
				body := map[string]any{
					"title":    "Probe Voice Song",
					"style":    "acoustic folk pop, warm guitar",
					"lyrics":   "[Verse]\nMorning sun across the quiet street\n[Chorus]\nEvery song feels bright and sweet",
					"voice_id": st.voiceID,
				}
				if m := st.voiceModel(); m != "" {
					body["model"] = m
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("voice audio task %s missing clips", task.ID)
				}
				st.voiceClipID = task.Clips[0].ID
				return fmt.Sprintf("task=%s clips=%d clip=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "voice", Name: "voice_cover", Endpoint: "POST /v0/audio/{id}/covers (voice_id / vox_cover)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.voiceID == "" {
					return "", errSkipCase("no --voice-id supplied")
				}
				clipID := st.primaryClipID()
				if clipID == "" {
					clipID = st.voiceClipID
				}
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"title":    "Probe Voice Cover",
					"style":    "warm acoustic pop ballad",
					"lyrics":   "[Verse]\nSoft evening light across the bay\n[Chorus]\nSing along with me today",
					"voice_id": st.voiceID,
				}
				if m := st.voiceModel(); m != "" {
					body["model"] = m
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/covers", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("voice cover task %s missing clips", task.ID)
				}
				if st.voiceClipID == "" {
					st.voiceClipID = task.Clips[0].ID
				}
				return fmt.Sprintf("task=%s clips=%d clip=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "voice", Name: "voice_extend", Endpoint: "POST /v0/audio/{id}/extensions (voice_id / vox_extend)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.voiceID == "" {
					return "", errSkipCase("no --voice-id supplied")
				}
				// Suno's upstream vox_extend backend only executes when extending a
				// clip created with a voice (non-voice source clips remain stuck in
				// submitted). Prefer the clip produced by voice_create_audio/voice_cover,
				// falling back to --clip-id when running standalone.
				clipID := st.voiceClipID
				if clipID == "" {
					clipID = st.primaryClipID()
				}
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"continue_at": 15.0,
					"title":       "Probe Voice Extend",
					"style":       "warm acoustic pop ballad",
					"lyrics":      "[Outro]\nFading gently into starry skies",
					"voice_id":    st.voiceID,
				}
				if m := st.voiceModel(); m != "" {
					body["model"] = m
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/extensions", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("voice extend task %s missing clips", task.ID)
				}
				return fmt.Sprintf("task=%s clips=%d clip=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "voice", Name: "voice_enroll_flow", Endpoint: "GET /v0/voices/phrase + POST /v0/voices + GET /v0/tasks/{id} + GET /v0/voices/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if !st.voiceEnroll {
					return "", errSkipCase("pass --voice-enroll [--voice-sample=<path> --voice-verification=<path>] to test 2-step voice enrolment")
				}
				if (st.voiceSamplePath == "") != (st.voiceVerificationPath == "") {
					return "", fmt.Errorf("--voice-sample and --voice-verification must both be provided together for POST /v0/voices")
				}

				// Step 1: Obtain verification phrase (unless a pre-fetched --voice-phrase-id was supplied).
				phraseID := st.voicePhraseID
				phraseText := ""
				if phraseID == "" {
					lang := st.voiceLang
					if lang == "" {
						lang = "en"
					}
					phraseResp, err := c.do(ctx, http.MethodGet, "/v0/voices/phrase?language="+url.QueryEscape(lang), nil, nil)
					if err != nil {
						return "", err
					}
					if phraseResp.Status != http.StatusOK {
						return "", fmt.Errorf("get phrase HTTP %d: %s", phraseResp.Status, compactBody(phraseResp.Body))
					}
					var phrase struct {
						PhraseID   string `json:"phrase_id"`
						PhraseText string `json:"phrase_text"`
					}
					if err := json.Unmarshal(phraseResp.Body, &phrase); err != nil || phrase.PhraseID == "" {
						return "", fmt.Errorf("bad phrase payload: %s", compactBody(phraseResp.Body))
					}
					phraseID, phraseText = phrase.PhraseID, phrase.PhraseText
				}

				if st.voiceSamplePath == "" {
					return fmt.Sprintf("phrase_id=%s (%q) — pass --voice-sample=<path> --voice-verification=<path> --voice-phrase-id=%s to run POST /v0/voices", phraseID, phraseText, phraseID), nil
				}

				// Step 2: Store both recordings via POST /v0/files, submit POST /v0/voices, and poll GET /v0/tasks/{id}.
				rawSample, err := os.ReadFile(st.voiceSamplePath)
				if err != nil {
					return "", fmt.Errorf("read --voice-sample: %w", err)
				}
				rawVer, err := os.ReadFile(st.voiceVerificationPath)
				if err != nil {
					return "", fmt.Errorf("read --voice-verification: %w", err)
				}
				srcFile, err := c.uploadFile(ctx, filepath.Base(st.voiceSamplePath), rawSample)
				if err != nil {
					return "", fmt.Errorf("store source sample: %w", err)
				}
				verFile, err := c.uploadFile(ctx, filepath.Base(st.voiceVerificationPath), rawVer)
				if err != nil {
					return "", fmt.Errorf("store verification recording: %w", err)
				}

				task, err := submitAndPoll(ctx, c, "/v0/voices", map[string]any{
					"file_id":              srcFile.ID,
					"verification_file_id": verFile.ID,
					"phrase_id":            phraseID,
					"name":                 "Probe Recorded Voice",
					"description":          "Voice enrolled by v0-probe",
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if task.Voice == nil || task.Voice.ID == "" {
					return "", fmt.Errorf("voice create task %s missing voice result", task.ID)
				}
				if task.Voice.Source != "recording" || task.Voice.Status != "ready" {
					return "", fmt.Errorf("unexpected voice result: source=%q status=%q", task.Voice.Source, task.Voice.Status)
				}

				// Verify immediate read-back via GET /v0/voices/{id}.
				resp, err := c.do(ctx, http.MethodGet, "/v0/voices/"+task.Voice.ID, nil, nil)
				if err != nil {
					return "", fmt.Errorf("GET /v0/voices/%s: %w", task.Voice.ID, err)
				}
				if resp.Status != http.StatusOK {
					return "", fmt.Errorf("GET /v0/voices/%s HTTP %d: %s", task.Voice.ID, resp.Status, compactBody(resp.Body))
				}
				var got v0VoiceResp
				if err := json.Unmarshal(resp.Body, &got); err != nil {
					return "", fmt.Errorf("decode voice: %w", err)
				}
				if got.ID != task.Voice.ID || got.Source != "recording" || got.Status != "ready" {
					return "", fmt.Errorf("GET /v0/voices/%s mismatch: %+v", task.Voice.ID, got)
				}
				if st.voiceID == "" {
					st.voiceID = task.Voice.ID
				}
				return fmt.Sprintf("task=%s voice=%s source=%s status=%s", task.ID[:8], task.Voice.ID[:8], got.Source, got.Status), nil
			},
		},
	}
}
