package data

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// Suno takes a moment to know an upload, and may ask to slow down: both
// are waited out on the same account instead of failing the recording.
// Anything else it says is final.
func TestOAuthDriverVoiceStemIsRetriedWhileSunoCatchesUp(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	suno.script(func(s *voiceStudio) {
		s.stemAnswers = []studioAnswer{
			jsonAnswer(http.StatusNotFound, map[string]string{"detail": "Upload not found"}),
			jsonAnswer(http.StatusTooManyRequests, map[string]string{"detail": "Too many requests"}),
			{}, // Suno has caught up.
		}
	})

	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "", nil)
	clip, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{
		Audio:             testWAV(12),
		Extension:         "wav",
		VocalEndS:         12,
		WaitForProcessing: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if !clip.Ready() || clip.VoiceRecordingID != "rec-3" {
		t.Errorf("recording = %+v; want the third stem request's result", clip)
	}
	if _, stems, _, _ := suno.counters(); stems != 3 {
		t.Errorf("stem requested %d times, want 3", stems)
	}
	stem := "POST /api/processed_clip/voice-vox-stem"
	if calls := suno.allCalls(); !reflect.DeepEqual(calls, []string{
		"POST /api/uploads/audio/", "POST /s3/upload",
		"POST /api/uploads/audio/up-1/upload-finish/", stem, stem, stem,
	}) {
		t.Errorf("calls = %v; the upload must not be repeated while its stem is retried", calls)
	}

	// An upload Suno will not process is not tried again on its behalf.
	suno.script(func(s *voiceStudio) {
		s.stemAnswers = []studioAnswer{jsonAnswer(http.StatusBadRequest, map[string]string{"detail": "Audio is too short"})}
	})
	if _, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{
		Audio: testWAV(12), Extension: "wav", VocalEndS: 12,
	}); biz.SunoUpstreamStatus(err) != http.StatusBadRequest {
		t.Errorf("err = %v; want 400", err)
	}
	if _, stems, _, _ := suno.counters(); stems != 4 {
		t.Errorf("stem requested %d times in all, want 4", stems)
	}
}

// A recording or a match Suno has not decided yet is polled until it has,
// for as long as the caller allows.
func TestOAuthDriverVoiceWaitsForSunoToDecide(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	suno.script(func(s *voiceStudio) {
		s.stemStatuses = []string{"streaming"}
		s.clipStatuses = []string{"streaming", "complete"}
		s.matchStatus = "pending"
		s.matchPollStatuses = []string{"pending", "approved"}
	})
	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "", nil)

	clip, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{
		Audio: testWAV(12), VocalEndS: 12, WaitForProcessing: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if !clip.Ready() || clip.ID != "clip-1" || clip.VoiceRecordingID != "rec-1" {
		t.Errorf("clip = %+v; want it read complete", clip)
	}
	match, err := drv.SubmitVoiceVerification(context.Background(), in, biz.SunoVoiceVerificationRequest{
		VoiceRecordingID: "rec-1", VerificationRecordingID: "rec-2", PhraseID: "phrase-1", WaitForResult: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	if !match.Approved() || match.ID != "ver-1" {
		t.Errorf("match = %+v; want it read approved", match)
	}
	if _, _, clipReads, matchReads := suno.counters(); clipReads != 2 || matchReads != 2 {
		t.Errorf("clip read %d times and match %d times; want each polled until decided", clipReads, matchReads)
	}

	// With no time to wait, the last state is returned as it is.
	suno.script(func(s *voiceStudio) {
		s.stemStatuses = []string{"streaming"}
		s.matchStatus = "pending"
	})
	clip, err = drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{Audio: testWAV(12), VocalEndS: 12})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if clip.Ready() || clip.Status != "streaming" {
		t.Errorf("clip = %+v; want it still streaming", clip)
	}
	match, err = drv.SubmitVoiceVerification(context.Background(), in, biz.SunoVoiceVerificationRequest{
		VoiceRecordingID: "rec-1", VerificationRecordingID: "rec-2", PhraseID: "phrase-1",
	})
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	if match.Approved() || match.Rejected() {
		t.Errorf("match = %+v; want it still pending", match)
	}
	if _, _, clipReads, matchReads := suno.counters(); clipReads != 2 || matchReads != 2 {
		t.Errorf("clip read %d times and match %d times; want neither polled", clipReads, matchReads)
	}
}

// A recording Suno could not process is reported as such, and so is a
// match it rejected.
func TestOAuthDriverVoiceReportsWhatSunoRejected(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	suno.script(func(s *voiceStudio) { s.stemStatuses = []string{"error"} })

	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "", nil)
	clip, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{
		Audio: testWAV(12), Extension: "wav", VocalEndS: 12,
	})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if !clip.Failed() {
		t.Errorf("clip = %+v; want failed", clip)
	}

	suno.script(func(s *voiceStudio) {
		s.matchStatus = "rejected"
	})
	match, err := drv.SubmitVoiceVerification(context.Background(), in, biz.SunoVoiceVerificationRequest{
		VoiceRecordingID:        "rec-1",
		VerificationRecordingID: "rec-2",
		PhraseID:                "phrase-1",
	})
	if err != nil {
		t.Fatalf("submit verification: %v", err)
	}
	if !match.Rejected() {
		t.Errorf("verification = %+v; Suno's rejection is the client's to see", match)
	}
}

// Mid-poll JWT expiration (401) refreshes the bearer without repeating S3
// upload or verification submission, and transient 429/5xx poll errors are
// retried until the deadline.
func TestOAuthDriverVoicePollRefreshesJWTAndRetriesTransientErrors(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	suno.script(func(s *voiceStudio) {
		s.stemStatuses = []string{"streaming"}
		s.clipPollAnswers = []studioAnswer{
			jsonAnswer(http.StatusUnauthorized, map[string]string{"detail": "jwt expired"}),
			{}, // retried with refreshed token -> streaming
			jsonAnswer(http.StatusTooManyRequests, map[string]string{"detail": "slow down"}),
			jsonAnswer(http.StatusBadGateway, map[string]string{"detail": "bad gateway"}),
			{}, // final poll -> complete
		}
		s.clipStatuses = []string{"streaming", "streaming", "streaming", "streaming", "complete"}
		s.matchStatus = "pending"
		s.matchPollAnswers = []studioAnswer{
			jsonAnswer(http.StatusUnauthorized, map[string]string{"detail": "jwt expired"}),
			jsonAnswer(http.StatusServiceUnavailable, map[string]string{"detail": "try again"}),
			{}, // final poll -> approved
		}
		s.matchPollStatuses = []string{"pending", "pending", "approved"}
	})

	var forcedRefreshes int
	currentTok := "jwt-initial"
	refresher := func(_ context.Context, force bool) (string, error) {
		if force {
			forcedRefreshes++
			currentTok = "jwt-refreshed-" + string(rune('0'+forcedRefreshes))
		}
		return currentTok, nil
	}

	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "", nil)
	in.AccessToken = currentTok
	clip, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{
		Audio:             testWAV(12),
		VocalEndS:         12,
		WaitForProcessing: 5 * time.Second,
		RefreshToken:      refresher,
	})
	if err != nil {
		t.Fatalf("UploadVoiceRecording: %v", err)
	}
	if !clip.Ready() || clip.VoiceRecordingID != "rec-1" {
		t.Fatalf("clip = %+v; want ready rec-1", clip)
	}
	if uploads, _, clipReads, _ := suno.counters(); uploads != 1 || clipReads != 5 {
		t.Fatalf("uploads=%d clipReads=%d; want 1 upload and 5 clip polls", uploads, clipReads)
	}

	match, err := drv.SubmitVoiceVerification(context.Background(), in, biz.SunoVoiceVerificationRequest{
		VoiceRecordingID:        "rec-1",
		VerificationRecordingID: "rec-2",
		PhraseID:                "phrase-1",
		WaitForResult:           5 * time.Second,
		RefreshToken:            refresher,
	})
	if err != nil {
		t.Fatalf("SubmitVoiceVerification: %v", err)
	}
	if !match.Approved() {
		t.Fatalf("match = %+v; want approved", match)
	}
	if forcedRefreshes != 2 {
		t.Errorf("forcedRefreshes = %d, want 2 (one per 401)", forcedRefreshes)
	}
	if auths := suno.authOf("/api/processed_clip/clip-1"); len(auths) < 2 || auths[1] != "Bearer jwt-refreshed-1" {
		t.Errorf("clip poll auth headers = %v; want refreshed bearer on retry", auths)
	}
}
