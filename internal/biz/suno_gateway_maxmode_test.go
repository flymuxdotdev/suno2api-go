package biz

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// A Max Mode request is answered with two clips like any other generation.
// What Max Mode changes is the credits: twice as many for each clip.
func TestSunoGatewayMaxModeCostsTwicePerClip(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	clipQueue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, clipQueue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		return &SunoUpstreamResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1","up-2"]}`),
		}, nil
	}

	r := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"lyrics":"la la","style":"pop","max_mode":true,"duration":30}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
			MaxMode:         true,
		},
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", r.StatusCode, r.Body)
	}
	var out struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatal(err)
	}
	if out.TaskID == "" || out.Status != ClipUpstreamSubmitted {
		t.Fatalf("expected task_id receipt, got %s", r.Body)
	}
	if len(clipQueue.submits) != 1 || clipQueue.submits[0].TaskID.String() != out.TaskID {
		t.Fatalf("expected one submit task for %s, got %+v", out.TaskID, clipQueue.submits)
	}

	if err := f.uc.SubmitClip(context.Background(), clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	for _, id := range []string{"up-1", "up-2"} {
		clip, err := clipRepo.GetByClipID(context.Background(), id)
		if err != nil || clip == nil {
			t.Fatalf("GetByClipID(%s): %v", id, err)
		}
		if clip.TaskID == nil || clip.TaskID.String() != out.TaskID || clip.UpstreamStatus != ClipUpstreamSubmitted {
			t.Errorf("clip %s = %+v; want linked to task %s", id, clip, out.TaskID)
		}
		if clip.CreditsUsed != 10 {
			t.Errorf("clip %s credits_used = %d, want 10: a Max clip costs twice a normal one", id, clip.CreditsUsed)
		}
	}
	if used := f.keyRepo.keys[key.ID]; used.Credits != 20 || used.Songs != 2 {
		t.Errorf("key usage recorded = %d credits for %d clips, want 20 for 2", used.Credits, used.Songs)
	}
	entry, _ := f.logRepo.GetByRequestID(context.Background(), clipQueue.submits[0].RequestID)
	if entry == nil || entry.Credits != 20 || len(entry.Clips) != 2 {
		t.Errorf("usage log = %+v, want 20 credits for two clips", entry)
	}
	if p := entry.RequestParams; p == nil || p.MaxMode == nil || !*p.MaxMode || p.Duration == nil || *p.Duration != 30 {
		t.Errorf("usage log request params = %+v, want max_mode true and duration 30", p)
	}
}

func TestEstimatedCredits(t *testing.T) {
	normal := SunoGatewayRoute{Operation: "generate", TracksAsyncClip: true, EmitsType: SunoResourceClip}
	max := normal
	max.MaxMode = true

	if got := estimateCredits(normal, nil, 2); got != 10 {
		t.Errorf("a normal generation of two clips estimates %d credits, want 10", got)
	}
	if got := estimateCredits(max, nil, 2); got != 20 {
		t.Errorf("a Max generation of two clips estimates %d credits, want 20", got)
	}
	if got := estimateCredits(max, nil, 1); got != 10 {
		t.Errorf("a Max generation of one clip estimates %d credits, want 10", got)
	}
	// What Suno itself reports is taken over any estimate.
	if got := estimateCredits(max, []byte(`{"credits_spent":17}`), 2); got != 17 {
		t.Errorf("a generation Suno charged 17 estimates %d credits, want 17", got)
	}
}
