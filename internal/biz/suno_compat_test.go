package biz

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

type stubCompatObjectStore struct {
	ObjectStore
}

func (stubCompatObjectStore) PresignGet(_ context.Context, key string, _ time.Duration, _ string) (string, error) {
	return "https://s3.example.test/" + key, nil
}

func TestBuildSunoCompatTaskGatesOnMediaReadiness(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000100, 0).UTC()
	pipeline := &SunoClipPipelineUsecase{
		store: stubCompatObjectStore{},
		now:   func() time.Time { return now },
	}
	task := &SunoTask{
		ID:        uuid.New(),
		Operation: "generate",
		Status:    ClipUpstreamComplete,
		CreatedAt: now.Add(-30 * time.Second),
		UpdatedAt: now,
	}

	t.Run("upstream complete but media still ingesting stays IN_PROGRESS", func(t *testing.T) {
		clips := []*SunoClip{
			{
				ClipID:           "clip-1",
				Title:            "Song A",
				UpstreamStatus:   ClipUpstreamComplete,
				MediaStatus:      ClipMediaProcessing,
				UpstreamAudioURL: "https://cdn.suno.ai/clip-1.mp3",
			},
			{
				ClipID:         "clip-2",
				Title:          "Song B",
				UpstreamStatus: ClipUpstreamComplete,
				MediaStatus:    ClipMediaReady,
				AudioObjectKey: "clips/clip-2/audio.m4a",
			},
		}
		got := buildSunoCompatTask(ctx, pipeline, task, clips)
		if got.Status != "IN_PROGRESS" || got.Progress != "50%" || got.FinishTime != 0 {
			t.Fatalf("ingesting task = status:%q progress:%q finish:%d; want IN_PROGRESS / 50%% / 0", got.Status, got.Progress, got.FinishTime)
		}
		if len(got.Clips) != 2 || got.Clips[0].Status != ClipUpstreamStreaming || got.Clips[0].AudioURL != nil {
			t.Fatalf("clip[0] should remain gated streaming without audio_url, got %+v", got.Clips[0])
		}
	})

	t.Run("all clips media ready transitions to SUCCESS with audio_url", func(t *testing.T) {
		clips := []*SunoClip{
			{
				ClipID:         "clip-1",
				Title:          "Song A",
				UpstreamStatus: ClipUpstreamComplete,
				MediaStatus:    ClipMediaReady,
				AudioObjectKey: "clips/clip-1/audio.m4a",
				CoverObjectKey: "clips/clip-1/cover.jpg",
			},
		}
		got := buildSunoCompatTask(ctx, pipeline, task, clips)
		if got.Status != "SUCCESS" || got.Progress != "100%" || got.FinishTime != now.Unix() {
			t.Fatalf("ready task = status:%q progress:%q finish:%d; want SUCCESS / 100%% / %d", got.Status, got.Progress, got.FinishTime, now.Unix())
		}
		if len(got.Clips) != 1 || got.Clips[0].AudioURL == nil || *got.Clips[0].AudioURL == "" {
			t.Fatalf("clip[0] missing presigned audio_url: %+v", got.Clips)
		}
	})

	t.Run("all clips failed transitions to FAILURE with error message", func(t *testing.T) {
		clips := []*SunoClip{
			{
				ClipID:         "clip-err",
				Title:          "Song Err",
				UpstreamStatus: ClipUpstreamError,
				MediaStatus:    ClipMediaFailed,
				ErrorMessage:   "moderation rejected",
			},
		}
		got := buildSunoCompatTask(ctx, pipeline, task, clips)
		if got.Status != "FAILURE" || got.FailReason != "moderation rejected" || got.FinishTime == 0 {
			t.Fatalf("failed task = %+v; want FAILURE with fail_reason", got)
		}
	})
}

func TestGatewayUsageLogRecordsClientPathAndModelMapping(t *testing.T) {
	f := newGatewayFixture()
	f.uc.UseModelMappingSource(StaticSunoModelMapping{
		Mapping: map[string]string{
			"chirp-v3*": "v6-mini",
		},
	})
	rawKey, _ := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc-1", 10, "tok-1")
	if _, err := f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{
		Name:         acc.Name,
		Priority:     acc.Priority,
		Weight:       acc.Weight,
		ModelMapping: map[string]string{"v6-mini": "v6"},
	}); err != nil {
		t.Fatalf("update account model mapping: %v", err)
	}
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Path != "/v0/audio" {
			t.Fatalf("driver received path=%q; want /v0/audio", req.Path)
		}
		if req.ResolvedModel != StudioModelV6 {
			t.Fatalf("driver ResolvedModel=%q; want %q", req.ResolvedModel, StudioModelV6)
		}
		return &SunoUpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        []byte(`{"clips":[{"id":"clip-1","title":"Mapped Song"}]}`),
		}, nil
	}

	resp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ClientPath:  "/suno/submit/MUSIC",
		ContentType: "application/json",
		Body:        []byte(`{"description":"mapped test"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "chirp-v3-0",
			RequiredModel: StudioModelFor("chirp-v3-0"),
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Handle status=%d body=%s", resp.StatusCode, resp.Body)
	}

	logged, err := f.logRepo.GetByRequestID(context.Background(), resp.RequestID)
	if err != nil || logged == nil {
		t.Fatalf("usage log missing: %v", err)
	}
	if logged.Endpoint != "POST /suno/submit/MUSIC" {
		t.Fatalf("Endpoint = %q; want %q", logged.Endpoint, "POST /suno/submit/MUSIC")
	}
	if logged.RequestedModel != "chirp-v3-0" {
		t.Fatalf("RequestedModel = %q; want %q", logged.RequestedModel, "chirp-v3-0")
	}
	if logged.Model != "v6" {
		t.Fatalf("Model = %q; want %q", logged.Model, "v6")
	}
}
