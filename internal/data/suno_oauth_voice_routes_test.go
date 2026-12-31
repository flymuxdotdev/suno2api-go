package data

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// The enrolment routes compose the Studio calls of the voice flow and answer
// in Suno's own /v0/ shape; recordings are uploaded directly via
// UploadVoiceRecording by the async worker.
func TestOAuthDriverVoiceEnrolmentRoutes(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	ctx := context.Background()

	status, phrase := forward(t, drv, voiceRequest(http.MethodGet, "/v0/voices/phrase", "language=zh", nil))
	wantOK(t, status, phrase)
	if phrase["phrase_id"] != "phrase-1" || phrase["phrase_text"] != "请朗读这句话" {
		t.Errorf("phrase = %v", phrase)
	}
	// The phrase only counts on an account with room for the voice.
	if suno.count("GET /api/persona/get-personas/") != 1 || suno.count("GET /api/voice-verification/phrase/?language=zh") != 1 {
		t.Errorf("calls = %v; want the persona list and the phrase in Chinese", suno.allCalls())
	}

	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "", nil)
	source, err := drv.UploadVoiceRecording(ctx, in, biz.SunoVoiceRecordingUpload{
		Audio:             testWAV(12),
		Extension:         "wav",
		Filename:          "persona-preview-1.wav",
		VocalStartS:       0,
		VocalEndS:         12,
		WaitForProcessing: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("upload source: %v", err)
	}
	if source.ID != "clip-1" || source.VoiceRecordingID != "rec-1" || !source.Ready() || source.VocalEndS != 12.0 {
		t.Errorf("source recording = %+v", source)
	}
	if stem := suno.sent("/api/processed_clip/voice-vox-stem"); stem["upload_id"] != "up-1" ||
		stem["vocal_start_s"] != 0.0 || stem["vocal_end_s"] != 12.0 {
		t.Errorf("stem request = %v; want the upload and the vocal range", stem)
	}
	if upload := suno.sent("/api/uploads/audio/"); upload["extension"] != "wav" || upload["upload_type"] != "voice_recording" {
		t.Errorf("upload request = %v", upload)
	}
	if finish := suno.sent("/api/uploads/audio/up-1/upload-finish/"); finish["upload_type"] != "voice_recording" || finish["upload_filename"] == "" {
		t.Errorf("upload-finish request = %v", finish)
	}

	verification, err := drv.UploadVoiceRecording(ctx, in, biz.SunoVoiceRecordingUpload{
		Audio:             testWAV(5),
		Extension:         "wav",
		Filename:          "verification-1.wav",
		Verification:      true,
		WaitForProcessing: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("upload verification: %v", err)
	}
	if verification.VoiceRecordingID != "rec-2" {
		t.Errorf("verification recording = %+v", verification)
	}
	if stem := suno.sent("/api/processed_clip/voice-vox-stem"); stem["upload_id"] != "up-2" ||
		stem["recording_type"] != "verification" || stem["vocal_start_s"] != nil {
		t.Errorf("verification stem request = %v; want the recording type and no vocal range", stem)
	}
	uploads := suno.uploaded()
	if len(uploads) != 2 || !bytes.Equal(uploads[0].audio, testWAV(12)) || !bytes.Equal(uploads[1].audio, testWAV(5)) ||
		!strings.HasPrefix(uploads[0].filename, "persona-preview-") || !strings.HasSuffix(uploads[0].filename, ".wav") ||
		!strings.HasPrefix(uploads[1].filename, "verification-") || uploads[0].field != "form-field" {
		t.Errorf("uploads = %+v", uploads)
	}
	if got := suno.count("GET /api/persona/get-personas/"); got != 1 {
		t.Errorf("persona list asked %d times; want once for the phrase", got)
	}

	match, err := drv.SubmitVoiceVerification(ctx, in, biz.SunoVoiceVerificationRequest{
		VoiceRecordingID:        "rec-1",
		VerificationRecordingID: "rec-2",
		PhraseID:                "phrase-1",
	})
	if err != nil {
		t.Fatalf("submit verification: %v", err)
	}
	if match.ID != "ver-1" || match.Status != "approved" || match.VoiceRecordingID != "rec-1" ||
		match.VerificationPromptText != "请朗读这句话" {
		t.Errorf("verification = %+v", match)
	}

	created, err := drv.CreateVoicePersona(ctx, in, biz.SunoCreatePersonaRequest{
		VoiceRecordingID: "rec-1",
		VerificationID:   "ver-1",
		Name:             "My voice",
		VoxAudioID:       "clip-1",
		VocalStartS:      0,
		VocalEndS:        12,
	})
	if err != nil {
		t.Fatalf("create persona: %v", err)
	}
	persona := suno.sent("/api/persona/create/")
	for key, want := range map[string]any{
		"name": "My voice", "persona_type": "vox", "source": "random_song", "is_voice_recording": true,
		"voice_recording_id": "rec-1", "verification_id": "ver-1", "vox_audio_id": "clip-1", "vocal_end_s": 12.0,
	} {
		if persona[key] != want {
			t.Errorf("persona request %s = %v, want %v", key, persona[key], want)
		}
	}
	// root_clip_id belongs to personas made from a song.
	if _, has := persona["root_clip_id"]; has {
		t.Errorf("persona request carries root_clip_id: %v", persona)
	}
	if created.ID != "persona-1" || created.Name != "My voice" || !created.IsOwned || created.RootClipID != "" {
		t.Errorf("created = %+v; want Suno's persona, with no root clip", created)
	}

	// Every Studio call carried the account's session.
	for _, path := range []string{
		"/api/persona/get-personas/", "/api/voice-verification/phrase/", "/api/uploads/audio/",
		"/api/uploads/audio/up-1/upload-finish/", "/api/uploads/audio/up-2/upload-finish/", "/api/processed_clip/voice-vox-stem",
		"/api/voice-verification/", "/api/persona/create/",
	} {
		auth := suno.authOf(path)
		if len(auth) == 0 {
			t.Errorf("%s was not called", path)
		}
		for _, a := range auth {
			if a != "Bearer jwt-1" {
				t.Errorf("%s was called with Authorization %q", path, a)
			}
		}
	}
}

// An account that cannot hold another voice is not worth a phrase.
// The code lets the gateway report slot exhaustion cleanly.
func TestOAuthDriverVoiceFullAccount(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	suno.script(func(s *voiceStudio) { s.personas = 3 })

	status, body := forward(t, drv, voiceRequest(http.MethodGet, "/v0/voices/phrase", "", nil))
	wantStatus(t, status, body, http.StatusConflict, voiceSlotsFullCode)
	if suno.count("GET /api/voice-verification/phrase/") != 0 {
		t.Errorf("calls = %v; a full account must not be asked for a phrase", suno.allCalls())
	}
}

// What Suno refuses reaches the client as Suno said it, so a client written
// against Suno recognizes an expired phrase and asks for another.
func TestOAuthDriverVoiceKeepsSunoAnswers(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	expired := "Verification phrase expired or not found. Please request a new phrase."
	suno.script(func(s *voiceStudio) {
		s.failures = map[string]studioAnswer{
			"/api/voice-verification/":   jsonAnswer(http.StatusUnprocessableEntity, map[string]string{"detail": expired}),
			"/api/persona/get-personas/": jsonAnswer(http.StatusInternalServerError, map[string]string{"detail": "Something went wrong"}),
		}
	})

	_, err := drv.SubmitVoiceVerification(context.Background(), voiceRequest(http.MethodPost, "/v0/voices", "", nil), biz.SunoVoiceVerificationRequest{
		VoiceRecordingID:        "rec-1",
		VerificationRecordingID: "rec-2",
		PhraseID:                "phrase-1",
	})
	if biz.SunoUpstreamStatus(err) != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422 (err=%v)", biz.SunoUpstreamStatus(err), err)
	}
	if biz.SunoUpstreamMessage(err) != expired {
		t.Errorf("error = %q, want Suno's detail %q", biz.SunoUpstreamMessage(err), expired)
	}
	status, body := forward(t, drv, voiceRequest(http.MethodGet, "/v0/voices/phrase", "", nil))
	wantStatus(t, status, body, http.StatusInternalServerError, "upstream_error")
}

// What Suno would refuse is refused before Suno is asked.
func TestOAuthDriverVoiceRefusesIncompleteRequests(t *testing.T) {
	drv, suno := newVoiceStudio(t)

	// A persona is created from an approved match.
	in := voiceRequest(http.MethodPost, "/v0/voices", "", nil)
	if _, err := drv.CreateVoicePersona(context.Background(), in, biz.SunoCreatePersonaRequest{
		VoiceRecordingID: "rec-1",
		Name:             "My voice",
		VoxAudioID:       "clip-1",
	}); biz.SunoUpstreamStatus(err) != http.StatusBadRequest {
		t.Errorf("missing verification_id err = %v; want 400", err)
	}

	// An empty upload is refused before contacting Studio.
	if _, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{Extension: "wav"}); biz.SunoUpstreamStatus(err) != http.StatusBadRequest {
		t.Errorf("empty upload err = %v; want 400", err)
	}

	if calls := suno.allCalls(); len(calls) != 0 {
		t.Errorf("Suno was called: %v", calls)
	}
}

// A generation with a voice sends the account's own persona ID. Custom
// mode is the combination Suno's client sends; simple mode keeps its task.
func TestOAuthDriverGenerateWithPersona(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	for _, tc := range []struct {
		mode, body, task string
	}{
		{"custom", `{"prompt":"pop ballad","lyrics":"la la la"}`, "vox"},
		{"simple", `{"description":"a pop ballad"}`, "agentic_thinking"},
	} {
		in := voiceRequest(http.MethodPost, "/v0/audio", "", []byte(tc.body))
		in.PersonaID = "persona-1"
		status, body := forward(t, drv, in)
		wantOK(t, status, body)
		sent := suno.sent("/api/generate/v2/")
		if sent["persona_id"] != "persona-1" || sent["task"] != tc.task {
			t.Errorf("%s mode: persona_id = %v, task = %v; want persona-1 and %s", tc.mode, sent["persona_id"], sent["task"], tc.task)
		}
	}
}

// A client-uploaded source recording in a non-WAV format (e.g. MP3) is
// forwarded verbatim with its extension and vocal_start_s/vocal_end_s range
// even when vocal_start_s exceeds 30 s.
func TestOAuthDriverVoiceSourceRecordingPassthrough(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	rawMP3 := []byte("ID3\x03\x00\x00\x00\x00\x00\x00raw-mp3-payload-bytes")
	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "", nil)

	clip, err := drv.UploadVoiceRecording(context.Background(), in, biz.SunoVoiceRecordingUpload{
		Audio:             rawMP3,
		Extension:         "mp3",
		Filename:          "persona-preview-1.mp3",
		VocalStartS:       60,
		VocalEndS:         90,
		WaitForProcessing: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("upload mp3: %v", err)
	}
	if !clip.Ready() {
		t.Errorf("clip = %+v; want ready", clip)
	}

	if upload := suno.sent("/api/uploads/audio/"); upload["extension"] != "mp3" || upload["upload_type"] != "voice_recording" {
		t.Errorf("upload request = %v; want extension=mp3", upload)
	}
	if stem := suno.sent("/api/processed_clip/voice-vox-stem"); stem["vocal_start_s"] != 60.0 || stem["vocal_end_s"] != 90.0 {
		t.Errorf("stem request = %v; want vocal_start_s=60 vocal_end_s=90", stem)
	}
	uploads := suno.uploaded()
	if len(uploads) != 1 || !bytes.Equal(uploads[0].audio, rawMP3) || !strings.HasSuffix(uploads[0].filename, ".mp3") {
		t.Errorf("S3 upload = %+v; want verbatim raw MP3 with .mp3 filename", uploads)
	}
}

func TestOAuthDriverVoiceCreateForcesIsPublicFalse(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	if _, err := drv.CreateVoicePersona(context.Background(), voiceRequest(http.MethodPost, "/v0/voices", "", nil), biz.SunoCreatePersonaRequest{
		VoiceRecordingID: "rec-1",
		VerificationID:   "ver-1",
		VoxAudioID:       "clip-1",
		Name:             "Private",
		IsPublic:         true,
	}); err != nil {
		t.Fatalf("CreateVoicePersona: %v", err)
	}
	sent := suno.sent("/api/persona/create/")
	if sent["is_public"] != false {
		t.Fatalf("POST /api/persona/create/ sent is_public=%v; want false", sent["is_public"])
	}
}
