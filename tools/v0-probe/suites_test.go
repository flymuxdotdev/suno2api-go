package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func findCase(t *testing.T, cases []probeCase, name string) probeCase {
	t.Helper()
	for _, tc := range cases {
		if tc.Name == name {
			return tc
		}
	}
	t.Fatalf("case %q not found", name)
	return probeCase{}
}

func TestInfillAndFullSongProbe(t *testing.T) {
	var sawInfillReq map[string]any
	var sawFullSongReq map[string]any
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v0/audio/clip-src-1/infill":
			if err := json.NewDecoder(r.Body).Decode(&sawInfillReq); err != nil {
				t.Errorf("decode infill body: %v", err)
			}
			_, _ = w.Write([]byte(`{"task_id":"task-infill-1","status":"submitted"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-infill-1":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-infill-1","status":"complete","clips":[{"id":"clip-infill-1","status":"complete","audio_url":"%s/infill.mp3","metadata":{"duration":10.0}}]}`, srvURL)))
		case r.Method == http.MethodPost && r.URL.Path == "/v0/audio/clip-infill-1/full-song":
			if err := json.NewDecoder(r.Body).Decode(&sawFullSongReq); err != nil {
				t.Errorf("decode full-song body: %v", err)
			}
			_, _ = w.Write([]byte(`{"task_id":"task-full-1","status":"submitted"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-full-1":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-full-1","status":"complete","clips":[{"id":"clip-full-1","status":"complete","audio_url":"%s/full.mp3","metadata":{"duration":32.5}}]}`, srvURL)))
		case r.Method == http.MethodGet && (r.URL.Path == "/infill.mp3" || r.URL.Path == "/full.mp3"):
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	st := &probeState{
		vocalClipID: "clip-src-1",
		taskTimeout: 10 * time.Second,
	}
	tc := findCase(t, buildDerivativeCases(st), "infill_and_full_song")
	c := newProbeClient(srv.URL, "sk-test", 5*time.Second)

	detail, err := tc.Run(context.Background(), c)
	if err != nil {
		t.Fatalf("infill_and_full_song failed: %v", err)
	}
	if !strings.Contains(detail, "dur=32.5s") {
		t.Errorf("detail = %q; want dur=32.5s", detail)
	}
	if got, _ := sawInfillReq["max_mode"].(bool); !got {
		t.Errorf("infill max_mode = %v; want true", sawInfillReq["max_mode"])
	}
	if got, _ := sawInfillReq["negative_style"].(string); got == "" {
		t.Errorf("infill negative_style is empty")
	}
	controls, _ := sawInfillReq["controls"].(map[string]any)
	if got, _ := controls["variety"].(float64); got != 2 {
		t.Errorf("infill controls.variety = %v; want 2", controls["variety"])
	}
	if got, _ := sawFullSongReq["is_infill"].(bool); !got {
		t.Errorf("full-song is_infill = %v; want true", sawFullSongReq["is_infill"])
	}
}

func TestV61ModelProbes(t *testing.T) {
	tests := []struct {
		caseName     string
		wantReqModel string
		respModel    string
		wantErr      bool
	}{
		{caseName: "audio_create_v61", wantReqModel: "v6.1", respModel: "chirp-junco", wantErr: false},
		{caseName: "audio_create_v61", wantReqModel: "v6.1", respModel: "v6", wantErr: true},
		{caseName: "audio_create_v61_wild", wantReqModel: "v6.1-wild", respModel: "chirp-junco-wild", wantErr: false},
		{caseName: "audio_create_v61_wild", wantReqModel: "v6.1-wild", respModel: "chirp-hawk", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.caseName+"_"+tt.respModel, func(t *testing.T) {
			var gotReqModel string
			var srvURL string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v0/audio":
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					gotReqModel, _ = body["model"].(string)
					_, _ = w.Write([]byte(`{"task_id":"task-m-1","status":"submitted"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-m-1":
					_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-m-1","status":"complete","clips":[{"id":"clip-m-1","status":"complete","audio_url":"%s/a.mp3","metadata":{"model":%q}}]}`, srvURL, tt.respModel)))
				case r.Method == http.MethodGet && r.URL.Path == "/a.mp3":
					w.Header().Set("Content-Type", "audio/mpeg")
					_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			srvURL = srv.URL

			st := &probeState{taskTimeout: 10 * time.Second}
			tc := findCase(t, buildCoreCases(st), tt.caseName)
			c := newProbeClient(srv.URL, "sk-test", 5*time.Second)

			_, err := tc.Run(context.Background(), c)
			if gotReqModel != tt.wantReqModel {
				t.Errorf("request model = %q; want %q", gotReqModel, tt.wantReqModel)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v; wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestAudioCreateMIDICustomProbe(t *testing.T) {
	t.Run("skip without midi_upload_id", func(t *testing.T) {
		st := &probeState{taskTimeout: 5 * time.Second}
		tc := findCase(t, buildCoreCases(st), "audio_create_midi_custom")
		c := newProbeClient("http://127.0.0.1:1", "sk-test", time.Second)

		_, err := tc.Run(context.Background(), c)
		var skipErr skipCaseErr
		if !errors.As(err, &skipErr) {
			t.Fatalf("err = %v; want skipCaseErr", err)
		}
	})

	t.Run("custom lyrics style and midi_upload_id yields 2 downloadable clips", func(t *testing.T) {
		const midiID = "midi-upload-12345678"
		var sawReq map[string]any
		var audioFetches int
		var srvURL string

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v0/audio":
				if err := json.NewDecoder(r.Body).Decode(&sawReq); err != nil {
					t.Errorf("decode audio body: %v", err)
				}
				_, _ = w.Write([]byte(`{"task_id":"task-midi-custom-1","status":"submitted"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-midi-custom-1":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-midi-custom-1","status":"complete","clips":[{"id":"clip-mc-1","status":"complete","audio_url":"%s/c1.mp3"},{"id":"clip-mc-2","status":"complete","audio_url":"%s/c2.mp3"}]}`, srvURL, srvURL)))
			case r.Method == http.MethodGet && (r.URL.Path == "/c1.mp3" || r.URL.Path == "/c2.mp3"):
				audioFetches++
				w.Header().Set("Content-Type", "audio/mpeg")
				_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		st := &probeState{
			uploadedMIDIID: midiID,
			taskTimeout:    10 * time.Second,
		}
		tc := findCase(t, buildCoreCases(st), "audio_create_midi_custom")
		c := newProbeClient(srv.URL, "sk-test", 5*time.Second)

		detail, err := tc.Run(context.Background(), c)
		if err != nil {
			t.Fatalf("audio_create_midi_custom failed: %v", err)
		}
		if got, _ := sawReq["midi_upload_id"].(string); got != midiID {
			t.Errorf("midi_upload_id = %q; want %q", got, midiID)
		}
		if got, _ := sawReq["lyrics"].(string); strings.TrimSpace(got) == "" {
			t.Errorf("lyrics should be non-empty in custom mode")
		}
		if got, _ := sawReq["style"].(string); strings.TrimSpace(got) == "" {
			t.Errorf("style should be non-empty in custom mode")
		}
		if _, hasDesc := sawReq["description"]; hasDesc {
			t.Errorf("description should be omitted in custom mode, got %v", sawReq["description"])
		}
		if audioFetches != 2 {
			t.Errorf("audioFetches = %d; want 2", audioFetches)
		}
		if !strings.Contains(detail, "clips=2") {
			t.Errorf("detail = %q; want clips=2", detail)
		}
	})

	t.Run("fails when fewer than 2 clips returned", func(t *testing.T) {
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v0/audio":
				_, _ = w.Write([]byte(`{"task_id":"task-midi-custom-1","status":"submitted"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-midi-custom-1":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-midi-custom-1","status":"complete","clips":[{"id":"clip-mc-1","status":"complete","audio_url":"%s/c1.mp3"}]}`, srvURL)))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		st := &probeState{
			uploadedMIDIID: "midi-upload-12345678",
			taskTimeout:    10 * time.Second,
		}
		tc := findCase(t, buildCoreCases(st), "audio_create_midi_custom")
		c := newProbeClient(srv.URL, "sk-test", 5*time.Second)

		if _, err := tc.Run(context.Background(), c); err == nil {
			t.Fatal("expected error when only 1 clip returned, got nil")
		}
	})
}

func TestExternalClipProbes(t *testing.T) {
	t.Run("skip without external-clip-id", func(t *testing.T) {
		st := &probeState{taskTimeout: 5 * time.Second}
		c := newProbeClient("http://127.0.0.1:1", "sk-test", time.Second)
		cases := []probeCase{
			findCase(t, buildFreeReadOnlyCases(st), "audio_waveform_external"),
			findCase(t, buildDerivativeCases(st), "stems_external_migrate"),
			findCase(t, buildDerivativeCases(st), "midi_external_migrate"),
			findCase(t, buildVoiceCases(st), "voice_from_audio_external_migrate"),
		}
		for _, tc := range cases {
			_, err := tc.Run(context.Background(), c)
			var skipErr skipCaseErr
			if !errors.As(err, &skipErr) {
				t.Errorf("%s: err = %v; want skipCaseErr", tc.Name, err)
			}
		}
	})

	t.Run("run with external-clip-id", func(t *testing.T) {
		const extID = "ext-clip-12345678"
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v0/audio/"+extID+"/waveform":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"audio_id":%q,"status":"complete","waveform":[0.1,0.5,0.2]}`, extID)))
			case r.Method == http.MethodPost && r.URL.Path == "/v0/audio/"+extID+"/stems":
				_, _ = w.Write([]byte(`{"task_id":"task-stems-ext","status":"submitted"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-stems-ext":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-stems-ext","status":"complete","stems":{"id":"sg-1","source_audio_id":%q,"mode":"two","status":"complete","stems":[{"name":"Vocals","audio_id":"s-1","status":"complete","audio_url":"%s/v.mp3"}]}}`, extID, srvURL)))
			case r.Method == http.MethodPost && r.URL.Path == "/v0/audio/"+extID+"/midi":
				_, _ = w.Write([]byte(`{"task_id":"task-midi-ext","status":"submitted"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-midi-ext":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-midi-ext","status":"complete","midi":{"status":"ok","url":"%s/out.mid","instruments":[{"name":"Piano","program":0,"note_count":1,"notes":[{"pitch":60,"start":0,"end":1,"velocity":80}]}]}}`, srvURL)))
			case r.Method == http.MethodGet && r.URL.Path == "/out.mid":
				w.Header().Set("Content-Type", "audio/midi")
				_, _ = w.Write(makeSyntheticMIDI())
			case r.Method == http.MethodPost && r.URL.Path == "/v0/voices/from-audio":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["audio_id"] != extID {
					t.Errorf("voice from-audio audio_id = %v; want %s", body["audio_id"], extID)
				}
				_, _ = w.Write([]byte(`{"task_id":"task-voice-ext","status":"submitted"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-voice-ext":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"task-voice-ext","status":"complete","voice":{"id":"voice-ext-1","name":"Probe","source":"generated_clip","root_clip_id":%q,"status":"ready"}}`, extID)))
			case r.Method == http.MethodGet && r.URL.Path == "/v0/voices/voice-ext-1":
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"voice-ext-1","name":"Probe","source":"generated_clip","root_clip_id":%q,"status":"ready"}`, extID)))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		st := &probeState{
			externalClipID: extID,
			taskTimeout:    10 * time.Second,
		}
		c := newProbeClient(srv.URL, "sk-test", 5*time.Second)

		cases := []probeCase{
			findCase(t, buildFreeReadOnlyCases(st), "audio_waveform_external"),
			findCase(t, buildDerivativeCases(st), "stems_external_migrate"),
			findCase(t, buildDerivativeCases(st), "midi_external_migrate"),
			findCase(t, buildVoiceCases(st), "voice_from_audio_external_migrate"),
		}
		for _, tc := range cases {
			if _, err := tc.Run(context.Background(), c); err != nil {
				t.Errorf("%s failed: %v", tc.Name, err)
			}
		}
	})
}

func TestAdminSuiteSafeRoundTrip(t *testing.T) {
	t.Run("skip without admin-token", func(t *testing.T) {
		st := &probeState{}
		c := newProbeClient("http://127.0.0.1:1", "", time.Second)
		for _, tc := range buildAdminCases(st) {
			_, err := tc.Run(context.Background(), c)
			var skipErr skipCaseErr
			if !errors.As(err, &skipErr) {
				t.Errorf("%s: err = %v; want skipCaseErr", tc.Name, err)
			}
		}
	})

	t.Run("readonly when target IDs omitted", func(t *testing.T) {
		patchCalled := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer sk-admin-secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if r.Method == http.MethodPatch {
				patchCalled = true
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/admin/suno/groups":
				_, _ = w.Write([]byte(`{"groups":[{"id":"grp-1","name":"Default","dispatch":"inherit","priorityOrder":"inherit","models":[],"allowedTiers":["pro"]}]}`))
			case "/api/admin/suno/accounts":
				_, _ = w.Write([]byte(`{"accounts":[{"id":"acc-1","name":"Main","tier":"premier","weight":1}]}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		st := &probeState{adminToken: "sk-admin-secret"}
		c := newProbeClient(srv.URL, "", 5*time.Second)
		for _, tc := range buildAdminCases(st) {
			detail, err := tc.Run(context.Background(), c)
			if err != nil {
				t.Fatalf("%s failed: %v", tc.Name, err)
			}
			if !strings.Contains(detail, "readonly") {
				t.Errorf("%s detail = %q; want readonly", tc.Name, detail)
			}
		}
		if patchCalled {
			t.Errorf("PATCH should not be called in read-only mode")
		}
	})

	t.Run("write and defer restore round-trip", func(t *testing.T) {
		group := adminGroupModel{
			ID:            "grp-12345678",
			Name:          "Test Group",
			Description:   "desc",
			Dispatch:      "priority",
			PriorityOrder: "high",
			Models:        []string{"v6.1"},
			AllowedTiers:  []string{"free", "pro"},
		}
		account := adminAccountModel{
			ID:             "acc-12345678",
			Name:           "Test Account",
			Note:           "note",
			Tier:           "pro",
			Priority:       10,
			Weight:         2,
			MaxConcurrency: 5,
			Group:          &adminAccountRef{ID: "grp-12345678"},
			Models:         []adminAccountModelItem{},
			ModelMapping:   map[string]string{},
		}
		groupPatchCount := 0
		accountPatchCount := 0

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer sk-admin-secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/admin/suno/groups":
				_ = json.NewEncoder(w).Encode(adminListGroupsResp{Groups: []adminGroupModel{group}})
			case r.Method == http.MethodPatch && r.URL.Path == "/api/admin/suno/groups/"+group.ID:
				groupPatchCount++
				var in struct {
					Name          string   `json:"name"`
					Description   string   `json:"description"`
					Dispatch      string   `json:"dispatch"`
					PriorityOrder string   `json:"priorityOrder"`
					Models        []string `json:"models"`
					AllowedTiers  []string `json:"allowedTiers"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				group.Name = in.Name
				group.Description = in.Description
				group.Dispatch = in.Dispatch
				group.PriorityOrder = in.PriorityOrder
				group.Models = in.Models
				group.AllowedTiers = in.AllowedTiers
				_ = json.NewEncoder(w).Encode(group)
			case r.Method == http.MethodGet && r.URL.Path == "/api/admin/suno/accounts":
				_ = json.NewEncoder(w).Encode(adminListAccountsResp{Accounts: []adminAccountModel{account}})
			case r.Method == http.MethodPatch && r.URL.Path == "/api/admin/suno/accounts/"+account.ID:
				accountPatchCount++
				var in struct {
					Name string `json:"name"`
					Tier string `json:"tier"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				account.Name = in.Name
				if in.Tier != "" {
					account.Tier = in.Tier
				}
				_ = json.NewEncoder(w).Encode(account)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		st := &probeState{
			adminToken:     "sk-admin-secret",
			adminGroupID:   group.ID,
			adminAccountID: account.ID,
		}
		c := newProbeClient(srv.URL, "", 5*time.Second)

		for _, tc := range buildAdminCases(st) {
			if _, err := tc.Run(context.Background(), c); err != nil {
				t.Fatalf("%s failed: %v", tc.Name, err)
			}
		}
		if groupPatchCount != 2 {
			t.Errorf("groupPatchCount = %d; want 2 (mutate + restore)", groupPatchCount)
		}
		if !slices.Equal(group.AllowedTiers, []string{"free", "pro"}) {
			t.Errorf("group.AllowedTiers after restore = %v; want [free pro]", group.AllowedTiers)
		}
		if accountPatchCount != 2 {
			t.Errorf("accountPatchCount = %d; want 2 (mutate + restore)", accountPatchCount)
		}
		if account.Tier != "pro" {
			t.Errorf("account.Tier after restore = %q; want pro", account.Tier)
		}
	})
}
