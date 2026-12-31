package data

import (
	"testing"
)

func TestAndroidGenParamsMarshalJSON(t *testing.T) {
	f64 := func(v float64) *float64 { return &v }
	i32 := func(v int32) *int32 { return &v }
	bptr := func(v bool) *bool { return &v }
	sptr := func(v string) *string { return &v }

	tests := []struct {
		name string
		in   *androidGenParams
		want string
	}{
		{
			name: "standard custom generation matches APK §4.1",
			in: &androidGenParams{
				Prompt: "[Verse]\nQuiet test\n[End]\n",
				MV:     "chirp-hawk",
				Tags:   "acoustic, soft",
				Title:  "compat probe",
				Metadata: androidGenMetadata{
					UserTier:   "plan-uuid-1",
					CreateMode: "custom",
				},
			},
			want: `{"prompt":"[Verse]\nQuiet test\n[End]\n","mv":"chirp-hawk","tags":"acoustic, soft","negative_tags":"","title":"compat probe","task":"","gpt_description_prompt":"","metadata":{"user_tier":"plan-uuid-1","create_mode":"custom","is_speech":false},"make_instrumental":false,"generation_type":"TEXT","hybrid_rewrite":false,"override_fields":[]}`,
		},
		{
			name: "instrumental simple mode with unescaped HTML characters",
			in: &androidGenParams{
				MV:                   "chirp-hawk",
				GptDescriptionPrompt: "rock & roll <loud> > soft",
				Task:                 "agentic_thinking",
				MakeInstrumental:     true,
				Metadata: androidGenMetadata{
					UserTier:   "plan-1",
					CreateMode: "simple",
				},
			},
			want: `{"prompt":"","mv":"chirp-hawk","tags":"","negative_tags":"","title":"","task":"agentic_thinking","gpt_description_prompt":"rock & roll <loud> > soft","metadata":{"user_tier":"plan-1","create_mode":"simple","is_speech":false},"make_instrumental":true,"generation_type":"TEXT","hybrid_rewrite":false,"override_fields":[]}`,
		},
		{
			name: "infill matches APK §4.2 with kdouble integral and fractional floats",
			in: &androidGenParams{
				Prompt:         "new lyrics",
				MV:             "chirp-hawk",
				Tags:           "pop",
				Title:          "my song",
				Task:           "infill",
				ContinueClipID: "clip-src",
				InfillStartS:   f64(30),
				InfillEndS:     f64(45.5),
				IsRemix:        true,
				Metadata: androidGenMetadata{
					UserTier:   "plan-1",
					CreateMode: "custom",
				},
			},
			want: `{"prompt":"new lyrics","mv":"chirp-hawk","tags":"pop","negative_tags":"","title":"my song","task":"infill","gpt_description_prompt":"","metadata":{"user_tier":"plan-1","create_mode":"custom","is_speech":false},"make_instrumental":false,"continue_clip_id":"clip-src","infill_start_s":30.0,"infill_end_s":45.5,"generation_type":"TEXT","is_remix":true,"hybrid_rewrite":false,"override_fields":[]}`,
		},
		{
			name: "infill with aligned prompt, context window, dur_s and metadata lyrics",
			in: &androidGenParams{
				Prompt:                 "[Chorus]\n暴雨的夜晚",
				MV:                     "chirp-hawk",
				Tags:                   "pop",
				Title:                  "my song",
				Task:                   "infill",
				ContinueClipID:         "clip-src",
				ContinuedAlignedPrompt: sptr("[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n尾声"),
				InfillStartS:           f64(21.72),
				InfillEndS:             f64(28),
				InfillDurS:             f64(6.28),
				InfillContextStartS:    f64(0),
				InfillContextEndS:      f64(50),
				IsRemix:                true,
				Metadata: androidGenMetadata{
					UserTier:      "plan-1",
					CreateMode:    "custom",
					InfillLyrics:  sptr("暴雨的夜晚"),
					LyricsUpdated: bptr(true),
				},
			},
			want: `{"prompt":"[Chorus]\n暴雨的夜晚","mv":"chirp-hawk","tags":"pop","negative_tags":"","title":"my song","task":"infill","gpt_description_prompt":"","metadata":{"user_tier":"plan-1","create_mode":"custom","is_speech":false,"infill_lyrics":"暴雨的夜晚","lyrics_updated":true},"make_instrumental":false,"continue_clip_id":"clip-src","continued_aligned_prompt":"[Intro]\n风吹来\n[Chorus]\n暴雨的夜晚\n尾声","infill_start_s":21.72,"infill_end_s":28.0,"infill_dur_s":6.28,"infill_context_start_s":0.0,"infill_context_end_s":50.0,"generation_type":"TEXT","is_remix":true,"hybrid_rewrite":false,"override_fields":[]}`,
		},
		{
			name: "control sliders, vocal gender, speech, backing_music, persona and captcha token",
			in: &androidGenParams{
				Prompt:    "hello world",
				MV:        "chirp-hawk",
				Tags:      "spoken word",
				Task:      "vox",
				PersonaID: "persona-1",
				Token:     "hcaptcha-tok",
				Metadata: androidGenMetadata{
					UserTier:     "plan-1",
					CreateMode:   "custom",
					IsSpeech:     true,
					BackingMusic: bptr(true),
					VocalGender:  "f",
					ControlSliders: &androidControlSliders{
						Weirdness:     f64(0.5),
						StyleWeight:   f64(1),
						AudioWeight:   f64(0.25),
						AugCreativity: i32(3),
					},
				},
			},
			want: `{"prompt":"hello world","mv":"chirp-hawk","tags":"spoken word","negative_tags":"","title":"","task":"vox","gpt_description_prompt":"","persona_id":"persona-1","metadata":{"user_tier":"plan-1","control_sliders":{"weirdness_constraint":0.5,"style_weight":1.0,"audio_weight":0.25,"aug_creativity":3},"vocal_gender":"f","create_mode":"custom","is_speech":true,"backing_music":true},"make_instrumental":false,"generation_type":"TEXT","token":"hcaptcha-tok","hybrid_rewrite":false,"override_fields":[]}`,
		},
		{
			name: "max mode and target length, where the live probe put them",
			in: &androidGenParams{
				Prompt:   "[Verse]\nloud <quiet> & soft\n",
				MV:       "chirp-hawk",
				Tags:     "acoustic, soft",
				Title:    "max probe",
				Duration: i32(30),
				IsRemix:  true,
				Metadata: androidGenMetadata{
					UserTier:   "plan-uuid-1",
					IsMaxMode:  bptr(true),
					CreateMode: "custom",
				},
			},
			want: `{"prompt":"[Verse]\nloud <quiet> & soft\n","mv":"chirp-hawk","tags":"acoustic, soft","negative_tags":"","title":"max probe","task":"","gpt_description_prompt":"","metadata":{"user_tier":"plan-uuid-1","create_mode":"custom","is_max_mode":true,"is_speech":false},"make_instrumental":false,"duration":30,"generation_type":"TEXT","is_remix":true,"hybrid_rewrite":false,"override_fields":[]}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := encodeJSONNoEscapeHTML(tc.in)
			if err != nil {
				t.Fatalf("encodeJSONNoEscapeHTML: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got:\n  %s\nwant:\n  %s", string(got), tc.want)
			}
		})
	}
}
