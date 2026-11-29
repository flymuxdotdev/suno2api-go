package main

import (
	"context"
	"fmt"
)

func buildDerivativeCases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "derivatives", Name: "cover_create", Endpoint: "POST /v0/audio/{id}/covers",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"title":        "Probe Jazz Cover",
					"style":        "smooth acoustic jazz, upright bass, brushed drums",
					"lyrics":       "[Verse]\nGolden light across the evening bay\n[Chorus]\nHold the melody and sing it loud",
					"instrumental": false,
					"vocal_gender": "female",
					"controls": map[string]any{
						"audio_influence": 0.5,
						"style_influence": 0.6,
						"weirdness":       0.3,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/covers", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("cover task %s missing clips", task.ID)
				}
				return fmt.Sprintf("task=%s clips=%d cover=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "derivatives", Name: "extend_and_full_song", Endpoint: "POST /v0/audio/{id}/extensions + /full-song",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"continue_at":  15.0,
					"title":        "Probe Extension",
					"style":        "indie pop, warm electric guitar",
					"lyrics":       "[Outro]\nDrifting softly into midnight air\nEchoes linger everywhere",
					"vocal_gender": "female",
					"controls": map[string]any{
						"style_influence": 0.6,
						"weirdness":       0.35,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				extTask, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/extensions", body, st.taskTimeout)
				if err != nil {
					return "", fmt.Errorf("extensions: %w", err)
				}
				if len(extTask.Clips) == 0 || extTask.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("extensions task %s missing clips", extTask.ID)
				}
				extClipID := extTask.Clips[0].ID
				st.extendedClipID = extClipID

				fullTask, err := submitAndPoll(ctx, c, "/v0/audio/"+extClipID+"/full-song", map[string]any{}, st.taskTimeout)
				if err != nil {
					return "", fmt.Errorf("full-song: %w", err)
				}
				if len(fullTask.Clips) == 0 || fullTask.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("full-song task %s missing clips", fullTask.ID)
				}
				dur := 0.0
				if fullTask.Clips[0].Metadata.Duration != nil {
					dur = *fullTask.Clips[0].Metadata.Duration
				}
				return fmt.Sprintf("ext=%s full=%s dur=%.1fs", extClipID[:8], fullTask.Clips[0].ID[:8], dur), nil
			},
		},
		{
			Suite: "derivatives", Name: "infill_create", Endpoint: "POST /v0/audio/{id}/infill",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"start_s":      5.0,
					"end_s":        15.0,
					"title":        "Probe Infill",
					"style":        "indie pop, bright synth",
					"lyrics":       "Starlight shines across the quiet sea",
					"vocal_gender": "female",
					"controls": map[string]any{
						"audio_influence": 0.5,
						"style_influence": 0.6,
						"weirdness":       0.35,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/infill", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("infill task %s missing clips", task.ID)
				}
				return fmt.Sprintf("task=%s clips=%d infill=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "derivatives", Name: "mashup_create", Endpoint: "POST /v0/audio/{id}/mashups",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				c1 := st.primaryClipID()
				c2 := st.secondaryClipID()
				if c1 == "" || c2 == "" {
					return "", errSkipCase("need two clips (--clip-id and --clip-id-2, or run core suite)")
				}
				body := map[string]any{
					"additional_audio_id": c2,
					"title":               "Probe Mashup",
					"style":               "dreamy indie pop mashup",
					"lyrics":              "[Chorus]\nTwo worlds blending into one bright sound",
					"instrumental":        false,
					"vocal_gender":        "female",
					"controls": map[string]any{
						"audio_influence": 0.5,
						"style_influence": 0.6,
						"weirdness":       0.35,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+c1+"/mashups", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("mashup task %s missing clips", task.ID)
				}
				return fmt.Sprintf("task=%s clips=%d mashup=%s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8]), nil
			},
		},
		{
			Suite: "derivatives", Name: "vocals_add", Endpoint: "POST /v0/audio/{id}/vocals (overpainting)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.instrumentalClipID
				if clipID == "" {
					clipID = st.primaryClipID()
				}
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"title":        "Probe Add Vocals",
					"style":        "warm indie folk vocal, soft harmony",
					"lyrics":       "[Verse]\nMoonlight falls upon the quiet road\n[Chorus]\nSing a gentle melody tonight",
					"start_s":      0.0,
					"end_s":        20.0,
					"vocal_gender": "female",
					"controls": map[string]any{
						"audio_influence": 0.5,
						"style_influence": 0.6,
						"weirdness":       0.35,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/vocals", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("vocals task %s missing clips", task.ID)
				}
				media, err := c.verifyAudioURL(ctx, *task.Clips[0].AudioURL)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("task=%s clips=%d clip=%s %s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8], media), nil
			},
		},
		{
			Suite: "derivatives", Name: "instrumental_add", Endpoint: "POST /v0/audio/{id}/instrumental (underpainting)",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				body := map[string]any{
					"title":   "Probe Add Instrumental",
					"style":   "warm cinematic strings, gentle acoustic guitar, soft brush drums",
					"start_s": 0.0,
					"end_s":   20.0,
					"controls": map[string]any{
						"audio_influence": 0.5,
						"style_influence": 0.6,
						"weirdness":       0.35,
					},
				}
				if st.model != "" {
					body["model"] = st.model
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/instrumental", body, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if len(task.Clips) == 0 || task.Clips[0].AudioURL == nil {
					return "", fmt.Errorf("instrumental task %s missing clips", task.ID)
				}
				media, err := c.verifyAudioURL(ctx, *task.Clips[0].AudioURL)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("task=%s clips=%d clip=%s %s", task.ID[:8], len(task.Clips), task.Clips[0].ID[:8], media), nil
			},
		},
		{
			Suite: "derivatives", Name: "stems_create", Endpoint: "POST /v0/audio/{id}/stems",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/stems", map[string]any{
					"mode": "two",
				}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if task.Stems == nil || len(task.Stems.Stems) == 0 {
					return "", fmt.Errorf("stems task %s returned empty stems", task.ID)
				}
				ready := 0
				for _, s := range task.Stems.Stems {
					if s.Status == "complete" && s.AudioURL != nil && *s.AudioURL != "" {
						ready++
					}
				}
				if ready == 0 {
					return "", fmt.Errorf("stems task %s had 0 complete stems with audio_url", task.ID)
				}
				return fmt.Sprintf("task=%s mode=%s stems=%d (ready=%d)", task.ID[:8], task.Stems.Mode, len(task.Stems.Stems), ready), nil
			},
		},
		{
			Suite: "derivatives", Name: "midi_create", Endpoint: "POST /v0/audio/{id}/midi",
			Run: func(ctx context.Context, c *probeClient) (string, error) {
				clipID := st.primaryClipID()
				if clipID == "" {
					return "", errSkipCase("no source clip available")
				}
				task, err := submitAndPoll(ctx, c, "/v0/audio/"+clipID+"/midi", map[string]any{}, st.taskTimeout)
				if err != nil {
					return "", err
				}
				if task.MIDI == nil || task.MIDI.Status != "ok" || task.MIDI.URL == nil || *task.MIDI.URL == "" {
					return "", fmt.Errorf("midi task %s missing midi result: %+v", task.ID, task.MIDI)
				}
				if len(task.MIDI.Instruments) == 0 {
					return "", fmt.Errorf("midi task %s returned 0 instruments", task.ID)
				}
				totalNotes := 0
				for idx, inst := range task.MIDI.Instruments {
					if inst.Notes == nil {
						return "", fmt.Errorf("midi instrument[%d] (%q) missing notes array", idx, inst.Name)
					}
					if len(inst.Notes) != inst.NoteCount {
						return "", fmt.Errorf("midi instrument[%d] (%q) note_count=%d but len(notes)=%d", idx, inst.Name, inst.NoteCount, len(inst.Notes))
					}
					for ni, n := range inst.Notes {
						if n.Pitch < 0 || n.Pitch > 127 || n.Start < 0 || n.End < n.Start || n.Velocity < 0 {
							return "", fmt.Errorf("midi instrument[%d] note[%d] invalid: %+v", idx, ni, n)
						}
					}
					totalNotes += len(inst.Notes)
				}
				if totalNotes == 0 {
					return "", fmt.Errorf("midi task %s returned 0 notes across %d instruments", task.ID, len(task.MIDI.Instruments))
				}
				raw, _, err := c.fetchMedia(ctx, *task.MIDI.URL, 10<<20)
				if err != nil {
					return "", fmt.Errorf("fetch midi file: %w", err)
				}
				if detectMediaMagic(raw) != "midi" {
					return "", fmt.Errorf("midi file missing MThd header (bytes=%d)", len(raw))
				}
				return fmt.Sprintf("task=%s bytes=%d instruments=%d notes=%d", task.ID[:8], len(raw), len(task.MIDI.Instruments), totalNotes), nil
			},
		},
	}
}
