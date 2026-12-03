package biz

import (
	"context"
	"testing"
	"time"
)

func TestApplyGlobalModelMapping(t *testing.T) {
	mapping := map[string]string{
		"chirp-v3-0": "v6-mini",
		"chirp-v3-5": "v6",
		"custom-in":  "chirp-crow",
	}

	tests := []struct {
		name          string
		reqModel      string
		defaultStudio string
		wantModel     string
		wantStudioMV  string
	}{
		{
			name:          "exact match",
			reqModel:      "chirp-v3-0",
			defaultStudio: "chirp-v3-0",
			wantModel:     "v6-mini",
			wantStudioMV:  StudioModelV6Mini,
		},
		{
			name:          "case insensitive exact match",
			reqModel:      "CHIRP-V3-0",
			defaultStudio: "chirp-v3-0",
			wantModel:     "v6-mini",
			wantStudioMV:  StudioModelV6Mini,
		},
		{
			name:          "another exact match",
			reqModel:      "chirp-v3-5",
			defaultStudio: "chirp-v3-5",
			wantModel:     "v6",
			wantStudioMV:  StudioModelV6,
		},
		{
			name:          "no prefix matching",
			reqModel:      "chirp-v3-0-beta",
			defaultStudio: "chirp-v3-0-beta",
			wantModel:     "chirp-v3-0-beta",
			wantStudioMV:  "chirp-v3-0-beta",
		},
		{
			name:          "custom target passes through verbatim",
			reqModel:      "custom-in",
			defaultStudio: StudioModelV6,
			wantModel:     "chirp-crow",
			wantStudioMV:  "chirp-crow",
		},
		{
			name:          "unmatched model passes through (not a whitelist)",
			reqModel:      "v6-wild",
			defaultStudio: StudioModelV6Wild,
			wantModel:     "v6-wild",
			wantStudioMV:  StudioModelV6Wild,
		},
		{
			name:          "non-generation route untouched",
			reqModel:      "",
			defaultStudio: "",
			wantModel:     "",
			wantStudioMV:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotModel, gotMV := ApplyGlobalModelMapping(mapping, tc.reqModel, tc.defaultStudio)
			if gotModel != tc.wantModel || gotMV != tc.wantStudioMV {
				t.Fatalf("ApplyGlobalModelMapping(%q, %q) = (%q, %q); want (%q, %q)",
					tc.reqModel, tc.defaultStudio, gotModel, gotMV, tc.wantModel, tc.wantStudioMV)
			}
		})
	}
}

func TestSunoModelMappingStoreAndSettingUsecase(t *testing.T) {
	settings := newMemSettingRepo()
	store := NewSunoModelMappingStore(settings)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }

	if got := store.Current(context.Background()); len(got) != 0 {
		t.Fatalf("expected empty initial mapping, got %v", got)
	}

	uc := NewSettingUsecase(settings, nil, nil, nil, nil, nil, nil, nil, nil)
	uc.SetModelMappingStore(store)
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingRead, PermSettingUpdate}},
	})

	saved, err := uc.SaveSunoModelMapping(ctx, map[string]string{
		" chirp-v3-0 ": " v6-mini ",
	})
	if err != nil {
		t.Fatalf("SaveSunoModelMapping: %v", err)
	}
	if saved["chirp-v3-0"] != "v6-mini" {
		t.Fatalf("saved mapping = %v; want chirp-v3-0 -> v6-mini", saved)
	}

	// Store cache was invalidated on save, so Current sees the new mapping immediately.
	live := store.Current(context.Background())
	if live["chirp-v3-0"] != "v6-mini" {
		t.Fatalf("live mapping = %v; want chirp-v3-0 -> v6-mini", live)
	}

	// Model names match exactly: '*' is refused.
	for _, bad := range []string{"*", "chirp-v3*", "*chirp"} {
		if _, err := uc.SaveSunoModelMapping(ctx, map[string]string{bad: "v6-mini"}); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	// Reading back via SettingUsecase returns the saved mapping.
	loaded, err := uc.SunoModelMapping(ctx)
	if err != nil {
		t.Fatalf("SunoModelMapping: %v", err)
	}
	if loaded["chirp-v3-0"] != "v6-mini" {
		t.Fatalf("loaded mapping = %v; want chirp-v3-0 -> v6-mini", loaded)
	}
}
