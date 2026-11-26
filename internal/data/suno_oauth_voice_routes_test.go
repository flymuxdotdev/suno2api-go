package data

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// The four enrolment routes compose the Studio calls of the voice flow and
// answer in Suno's own /v0/ shape.
func TestOAuthDriverVoiceEnrolmentRoutes(t *testing.T) {
	drv, suno := newVoiceStudio(t)

	status, phrase := forward(t, drv, voiceRequest(http.MethodGet, "/v0/voices/phrase", "language=zh", nil))
	wantOK(t, status, phrase)
	if phrase["phrase_id"] != "phrase-1" || phrase["phrase_text"] != "请朗读这句话" {
		t.Errorf("phrase = %v", phrase)
	}
	// The phrase only counts on an account with room for the voice.
	if suno.count("GET /api/persona/get-personas/") != 1 || suno.count("GET /api/voice-verification/phrase/?language=zh") != 1 {
		t.Errorf("calls = %v; want the persona list and the phrase in Chinese", suno.allCalls())
	}

	status, source := forward(t, drv, recordingRequest("vocal_start_s=0&vocal_end_s=12", 12))
	wantOK(t, status, source)
	if source["id"] != "clip-1" || source["voice_recording_id"] != "rec-1" || source["status"] != "complete" || source["vocal_end_s"] != 12.0 {
		t.Errorf("source recording = %v", source)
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

	status, verification := forward(t, drv, recordingRequest("recording_type=verification", 5))
	wantOK(t, status, verification)
	if verification["voice_recording_id"] != "rec-2" {
		t.Errorf("verification recording = %v", verification)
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
	if got := suno.count("GET /api/persona/get-personas/"); got != 2 {
		t.Errorf("persona list asked %d times; want one for the phrase and one for the source recording", got)
	}

	status, match := forward(t, drv, voiceRequest(http.MethodPost, "/v0/voices/verifications", "",
		[]byte(`{"voice_recording_id":"rec-1","verification_recording_id":"rec-2","phrase_id":"phrase-1"}`)))
	wantOK(t, status, match)
	if match["id"] != "ver-1" || match["status"] != "approved" || match["voice_recording_id"] != "rec-1" ||
		match["verification_prompt_text"] != "请朗读这句话" {
		t.Errorf("verification = %v", match)
	}

	status, created := forward(t, drv, voiceRequest(http.MethodPost, "/v0/voices", "",
		[]byte(`{"voice_recording_id":"rec-1","verification_id":"ver-1","name":"My voice","vox_audio_id":"clip-1","vocal_start_s":0,"vocal_end_s":12}`)))
	wantOK(t, status, created)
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
	if created["id"] != "persona-1" || created["name"] != "My voice" || created["is_owned"] != true || created["root_clip_id"] != "" {
		t.Errorf("created = %v; want Suno's persona, with no root clip", created)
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

// An account that cannot hold another voice is not worth a phrase or a
// source recording. The code lets the gateway try another account.
func TestOAuthDriverVoiceFullAccount(t *testing.T) {
	drv, suno := newVoiceStudio(t)
	suno.script(func(s *voiceStudio) { s.personas = 3 })

	status, body := forward(t, drv, voiceRequest(http.MethodGet, "/v0/voices/phrase", "", nil))
	wantStatus(t, status, body, http.StatusConflict, voiceSlotsFullCode)
	status, body = forward(t, drv, recordingRequest("", 12))
	wantStatus(t, status, body, http.StatusConflict, voiceSlotsFullCode)
	if suno.count("GET /api/voice-verification/phrase/") != 0 || suno.count("POST /api/uploads/audio/") != 0 {
		t.Errorf("calls = %v; a full account must be asked for neither a phrase nor an upload", suno.allCalls())
	}

	// The recording of the phrase takes no slot.
	status, body = forward(t, drv, recordingRequest("recording_type=verification", 5))
	wantOK(t, status, body)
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

	status, body := forward(t, drv, voiceRequest(http.MethodPost, "/v0/voices/verifications", "",
		[]byte(`{"voice_recording_id":"rec-1","verification_recording_id":"rec-2","phrase_id":"phrase-1"}`)))
	wantStatus(t, status, body, http.StatusUnprocessableEntity, "invalid_request")
	if body["error"] != expired {
		t.Errorf("error = %v, want Suno's detail", body["error"])
	}
	status, body = forward(t, drv, voiceRequest(http.MethodGet, "/v0/voices/phrase", "", nil))
	wantStatus(t, status, body, http.StatusInternalServerError, "upstream_error")
}

// What Suno would refuse is refused before Suno is asked.
func TestOAuthDriverVoiceRefusesIncompleteRequests(t *testing.T) {
	drv, suno := newVoiceStudio(t)

	// A persona is created from an approved match.
	status, body := forward(t, drv, voiceRequest(http.MethodPost, "/v0/voices", "",
		[]byte(`{"voice_recording_id":"rec-1","name":"My voice","vox_audio_id":"clip-1"}`)))
	wantStatus(t, status, body, http.StatusBadRequest, "invalid_request")

	// A recording that is empty, or not a WAV when no vocal range is given.
	empty := recordingRequest("", 12)
	empty.Body = nil
	status, body = forward(t, drv, empty)
	wantStatus(t, status, body, http.StatusBadRequest, "invalid_request")
	notWAV := recordingRequest("", 12)
	notWAV.Body = []byte("this is not a WAV, and long enough to pass the size check")
	status, body = forward(t, drv, notWAV)
	wantStatus(t, status, body, http.StatusBadRequest, "invalid_request")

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
	in := voiceRequest(http.MethodPost, "/v0/voices/recordings", "extension=mp3&vocal_start_s=60&vocal_end_s=90", rawMP3)
	in.ContentType = "application/octet-stream"

	status, body := forward(t, drv, in)
	wantOK(t, status, body)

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
