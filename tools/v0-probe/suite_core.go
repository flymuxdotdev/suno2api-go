package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func buildCoreCases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "core", Name: "audio_create_simple", Endpoint: "POST /v0/audio (simple) + GET /v0/tasks/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				body := map[string]any{
					"description":  "Upbeat acoustic folk song about a sunny road trip by the coast",
					"vocal_gender": "female",
					"duration":     30,
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 {
					return "", fmt.Errorf("task %s completed with 0 clips", task.ID)
				}
				first := task.Clips[0]
				if first.AudioURL == nil {
					return "", fmt.Errorf("clip %s missing audio_url", first.ID)
				}
				media, err := c.verifyAudioURL(ctx, *first.AudioURL)
				if err != nil {
					return "", err
				}
				if st.secondClipID == "" {
					st.secondClipID = first.ID
				}
				return fmt.Sprintf("task=%s clips=%d first=%s %s", task.ID[:8], len(task.Clips), first.ID[:8], media), nil
			},
		},
		{
			Suite: "core", Name: "audio_create_custom", Endpoint: "POST /v0/audio (custom + controls)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				body := map[string]any{
					"title":          "Probe Custom Song",
					"style":          "indie pop, warm electric guitar, crisp drums",
					"negative_style": "heavy metal, screaming",
					"lyrics":         "[Verse]\nGolden light across the evening bay\nFootsteps fading at the end of day\n[Chorus]\nHold the melody and sing it loud\nFloating softly past a silver cloud",
					"duration":       35,
					"controls": map[string]any{
						"style_influence": 0.65,
						"weirdness":       0.35,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 {
					return "", fmt.Errorf("task %s completed with 0 clips", task.ID)
				}
				first := task.Clips[0]
				if first.AudioURL == nil {
					return "", fmt.Errorf("clip %s missing audio_url", first.ID)
				}
				media, err := c.verifyAudioURL(ctx, *first.AudioURL)
				if err != nil {
					return "", err
				}
				if st.vocalClipID == "" {
					st.vocalClipID = first.ID
				}
				if st.secondClipID == "" && len(task.Clips) > 1 {
					st.secondClipID = task.Clips[1].ID
				}
				return fmt.Sprintf("task=%s clips=%d vocal_clip=%s %s", task.ID[:8], len(task.Clips), first.ID[:8], media), nil
			},
		},
		{
			Suite: "core", Name: "audio_create_instrumental_max", Endpoint: "POST /v0/audio (instrumental + max_mode)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				body := map[string]any{
					"title":        "Probe Max Instrumental",
					"style":        "cinematic ambient piano, soft strings",
					"instrumental": true,
					"max_mode":     true,
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("task %s missing clips/audio_url", task.ID)
				}
				st.instrumentalClipID = task.Clips[0].ID
				return fmt.Sprintf("task=%s clips=%d inst_clip=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "core", Name: "audio_create_v61", Endpoint: "POST /v0/audio (model=v6.1 / chirp-junco)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				return runModelProbe(ctx, c, st, "v6.1", "Probe v6.1 Track",
					"bright indie synth pop, clean bassline, crisp percussion",
					[]string{"v6.1", "chirp-junco"})
			},
		},
		{
			Suite: "core", Name: "audio_create_v61_wild", Endpoint: "POST /v0/audio (model=v6.1-wild / chirp-junco-wild)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				return runModelProbe(ctx, c, st, "v6.1-wild", "Probe v6.1-wild Track",
					"experimental electro jazz fusion, expressive analog synth",
					[]string{"v6.1-wild", "chirp-junco-wild", "v6.1", "chirp-junco"})
			},
		},
		{
			Suite: "core", Name: "audio_create_midi_custom", Endpoint: "POST /v0/audio (custom + lyrics + midi_upload_id)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.uploadedMIDIID == "" {
					return "", errSkipCase("no midi_upload_id available (run midi_upload in free suite)")
				}
				body := map[string]any{
					"title":          "Probe MIDI Custom Song",
					"style":          "synth pop, warm analog pads, crisp electronic drums",
					"lyrics":         "[Verse]\nNotes from a quiet score begin to glow\nColors rising in a steady flow\n[Chorus]\nPlay the melody into the night\nTurning simple chords to neon light",
					"midi_upload_id": st.uploadedMIDIID,
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) != 2 {
					return "", fmt.Errorf("task %s completed with %d clips; want 2", task.ID, len(task.Clips))
				}
				var firstMedia string
				for i, clip := range task.Clips {
					if clip.AudioURL == nil || strings.TrimSpace(*clip.AudioURL) == "" {
						return "", fmt.Errorf("clip[%d] %s missing audio_url", i, clip.ID)
					}
					media, err := c.verifyAudioURL(ctx, *clip.AudioURL)
					if err != nil {
						return "", fmt.Errorf("clip[%d] %s audio_url: %w", i, clip.ID, err)
					}
					if i == 0 {
						firstMedia = media
					}
				}
				return fmt.Sprintf("task=%s midi=%s clips=%d first=%s %s", shortID(task.ID), shortID(st.uploadedMIDIID), len(task.Clips), shortID(task.Clips[0].ID), firstMedia), nil
			},
		},
		{
			Suite: "core", Name: "download_wav_async", Endpoint: "POST /v0/audio/{id}/download (wav async)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no clip available for WAV download")
				}
				info, firstMs, cacheMs, err := pollWAVDownload(ctx, c, clipID, 90*time.Second)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("first=%dms cache=%dms %s", firstMs, cacheMs, info), nil
			},
		},
		{
			Suite: "core", Name: "download_external_wav_async", Endpoint: "POST /v0/audio/{ext_id}/download (wav async)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				if st.externalClipID == "" {
					return "", errSkipCase("no --external-clip-id supplied")
				}
				info, firstMs, cacheMs, err := pollWAVDownload(ctx, c, st.externalClipID, 90*time.Second)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("ext=%s first=%dms cache=%dms %s", st.externalClipID[:8], firstMs, cacheMs, info), nil
			},
		},
		{
			Suite: "core", Name: "sounds_create", Endpoint: "POST /v0/sounds + GET /v0/tasks/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				task, err := submitAndPoll(ctx, c, "/v0/sounds", map[string]any{
					"description": "warm vinyl crackle with soft lo-fi snare loop",
					"title":       "Probe Sound Loop",
					"tempo":       90,
					"loop":        true,
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("sounds task %s missing clips", task.ID)
				}
				first := task.Clips[0]
				media, err := c.verifyAudioURL(ctx, *first.AudioURL)
				if err != nil {
					return "", err
				}
				model := ""
				if first.Metadata.Model != nil {
					model = *first.Metadata.Model
				}
				return fmt.Sprintf("task=%s clips=%d model=%s %s", task.ID[:8], len(task.Clips), model, media), nil
			},
		},
		{
			Suite: "core", Name: "speech_create", Endpoint: "POST /v0/speech (controls + v6-mini) + GET /v0/tasks/{id}",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				task, err := submitAndPoll(ctx, c, "/v0/speech", map[string]any{
					"script":       "Welcome to Suno gateway probe. All systems are operating smoothly today.",
					"style":        "calm narrator, clear warm studio voice",
					"title":        "Probe Speech",
					"vocal_gender": "female",
					"duration":     15,
					"controls": map[string]any{
						"variety": 2,
					},
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("speech task %s missing clips", task.ID)
				}
				first := task.Clips[0]
				media, err := c.verifyAudioURL(ctx, *first.AudioURL)
				if err != nil {
					return "", err
				}
				model := ""
				if first.Metadata.Model != nil {
					model = *first.Metadata.Model
				}
				return fmt.Sprintf("task=%s clips=%d model=%s %s", task.ID[:8], len(task.Clips), model, media), nil
			},
		},
	}
}

func submitAndPoll(ctx context.Context, c *probeClient, path string, body any, timeout time.Duration) (*v0TaskResp, error) {
	resp, err := c.do(ctx, http.MethodPost, path, body, nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK && resp.Status != http.StatusCreated && resp.Status != http.StatusAccepted {
		return nil, fmt.Errorf("POST %s HTTP %d: %s", path, resp.Status, compactBody(resp.Body))
	}
	var sub v0SubmissionResp
	if err := json.Unmarshal(resp.Body, &sub); err != nil {
		return nil, fmt.Errorf("decode submission: %w (%s)", err, compactBody(resp.Body))
	}
	taskID := sub.effectiveID()
	if taskID == "" {
		return nil, fmt.Errorf("empty task id: %s", compactBody(resp.Body))
	}
	return c.pollTask(ctx, taskID, timeout)
}

func runModelProbe(ctx context.Context, c *probeClient, st *probeState, model, title, style string, acceptedModels []string) (string, error) {
	body := map[string]any{
		"title":        title,
		"style":        style,
		"instrumental": true,
		"duration":     20,
		"model":        model,
	}
	task, err := submitAndPoll(ctx, c, "/v0/audio", body, st.taskTimeout)
	if err != nil {
		return "", err
	}
	if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
		return "", fmt.Errorf("model %s task %s missing clips/audio_url", model, task.ID)
	}
	first := task.Clips[0]
	media, err := c.verifyAudioURL(ctx, *first.AudioURL)
	if err != nil {
		return "", err
	}
	gotModel := ""
	if first.Metadata.Model != nil {
		gotModel = strings.TrimSpace(*first.Metadata.Model)
	}
	if !matchesAcceptedModel(gotModel, acceptedModels) {
		return "", fmt.Errorf("requested model %q but clip %s reported metadata.model=%q (accepted=%v)", model, first.ID, gotModel, acceptedModels)
	}
	if st.secondClipID == "" {
		st.secondClipID = first.ID
	}
	return fmt.Sprintf("task=%s clips=%d clip=%s model=%s %s", shortID(task.ID), len(task.Clips), shortID(first.ID), gotModel, media), nil
}

func matchesAcceptedModel(got string, accepted []string) bool {
	g := strings.ToLower(strings.TrimSpace(got))
	if g == "" {
		return false
	}
	for _, want := range accepted {
		if g == strings.ToLower(strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}

func pollWAVDownload(ctx context.Context, c *probeClient, clipID string, timeout time.Duration) (wavInfo string, firstMs int64, cacheMs int64, err error) {
	deadline := time.Now().Add(timeout)
	var wavURL string
	first := true
	for {
		resp, derr := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{
			"format":  "wav",
			"confirm": true,
		}, nil)
		if derr != nil {
			return "", firstMs, 0, derr
		}
		if first {
			firstMs = resp.Elapsed.Milliseconds()
			first = false
		}
		if resp.Status != http.StatusOK {
			return "", firstMs, 0, fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
		}
		var dl v0DownloadResp
		if uerr := json.Unmarshal(resp.Body, &dl); uerr != nil {
			return "", firstMs, 0, uerr
		}
		if dl.Status == "ok" && dl.URL != nil && *dl.URL != "" {
			if dl.Format != "wav" {
				return "", firstMs, 0, fmt.Errorf("unexpected format=%q; want wav (%s)", dl.Format, compactBody(resp.Body))
			}
			wavURL = *dl.URL
			break
		}
		if dl.Status != "processing" {
			return "", firstMs, 0, fmt.Errorf("unexpected status=%q (%s)", dl.Status, compactBody(resp.Body))
		}
		if time.Now().After(deadline) {
			return "", firstMs, 0, fmt.Errorf("timed out waiting for WAV export after %v", timeout)
		}
		select {
		case <-ctx.Done():
			return "", firstMs, 0, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}

	raw, _, totalBytes, ferr := c.fetchMediaPrefix(ctx, wavURL, 64<<10)
	if ferr != nil {
		return "", firstMs, 0, fmt.Errorf("fetch WAV: %w", ferr)
	}
	info, herr := verifyWAVHeader(raw, totalBytes)
	if herr != nil {
		return "", firstMs, 0, herr
	}

	// Verify immediate S3 cache hit on follow-up call.
	rCache, cerr := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{
		"format":  "wav",
		"confirm": true,
	}, nil)
	if cerr != nil {
		return "", firstMs, 0, cerr
	}
	var dlCache v0DownloadResp
	if rCache.Status != http.StatusOK || json.Unmarshal(rCache.Body, &dlCache) != nil || dlCache.Status != "ok" || dlCache.Format != "wav" {
		return "", firstMs, 0, fmt.Errorf("cached WAV check failed: HTTP %d %s", rCache.Status, compactBody(rCache.Body))
	}
	return info, firstMs, rCache.Elapsed.Milliseconds(), nil
}

func pollMP3Download(ctx context.Context, c *probeClient, clipID string, timeout time.Duration) (mp3Info string, firstMs int64, cacheMs int64, err error) {
	deadline := time.Now().Add(timeout)
	var mp3URL string
	first := true
	for {
		resp, derr := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{
			"format":  "mp3",
			"confirm": true,
		}, nil)
		if derr != nil {
			return "", firstMs, 0, derr
		}
		if first {
			firstMs = resp.Elapsed.Milliseconds()
			first = false
		}
		if resp.Status != http.StatusOK {
			return "", firstMs, 0, fmt.Errorf("HTTP %d: %s", resp.Status, compactBody(resp.Body))
		}
		var dl v0DownloadResp
		if uerr := json.Unmarshal(resp.Body, &dl); uerr != nil {
			return "", firstMs, 0, uerr
		}
		if dl.Status == "ok" && dl.URL != nil && *dl.URL != "" {
			if dl.Format != "mp3" {
				return "", firstMs, 0, fmt.Errorf("unexpected format=%q; want mp3 (%s)", dl.Format, compactBody(resp.Body))
			}
			mp3URL = *dl.URL
			break
		}
		if dl.Status != "processing" {
			return "", firstMs, 0, fmt.Errorf("unexpected status=%q (%s)", dl.Status, compactBody(resp.Body))
		}
		if dl.Format != "mp3" {
			return "", firstMs, 0, fmt.Errorf("unexpected processing format=%q; want mp3 (%s)", dl.Format, compactBody(resp.Body))
		}
		if time.Now().After(deadline) {
			return "", firstMs, 0, fmt.Errorf("timed out waiting for MP3 conversion after %v", timeout)
		}
		select {
		case <-ctx.Done():
			return "", firstMs, 0, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}

	info, ferr := c.verifyAudioFormatURL(ctx, mp3URL, "mp3")
	if ferr != nil {
		return "", firstMs, 0, fmt.Errorf("fetch MP3: %w", ferr)
	}

	// Verify immediate S3 cache hit on follow-up call.
	rCache, cerr := c.do(ctx, http.MethodPost, "/v0/audio/"+clipID+"/download", map[string]any{
		"format":  "mp3",
		"confirm": true,
	}, nil)
	if cerr != nil {
		return "", firstMs, 0, cerr
	}
	var dlCache v0DownloadResp
	if rCache.Status != http.StatusOK || json.Unmarshal(rCache.Body, &dlCache) != nil || dlCache.Status != "ok" || dlCache.Format != "mp3" {
		return "", firstMs, 0, fmt.Errorf("cached MP3 check failed: HTTP %d %s", rCache.Status, compactBody(rCache.Body))
	}
	return info, firstMs, rCache.Elapsed.Milliseconds(), nil
}
