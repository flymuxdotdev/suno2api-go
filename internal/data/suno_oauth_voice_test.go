package data

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

// voiceStudio is a test Suno for the voice flow: it records what it is
// asked and answers the Studio calls the way Suno does.
//
// What it answers is scripted through its lists: a kind of call gets one
// entry per call, the n-th call the n-th entry, and the last entry again
// once a list is used up.
type voiceStudio struct {
	srv *httptest.Server
	mu  sync.Mutex

	// What the calls said, for the test's assertions.
	calls   []string                  // "METHOD /path?query", in order
	bodies  map[string]map[string]any // the last JSON body a path received
	auth    map[string][]string       // the Authorization headers a path received
	uploads []voiceUpload             // what the S3 form carried, in order

	// The script. Change it through script, between calls.
	personas          int            // what the persona list counts
	maxPersonas       int            // and what it says the account may hold
	stemAnswers       []studioAnswer // errors voice-vox-stem answers with
	stemStatuses      []string       // the status it reports otherwise
	clipStatuses      []string       // what reading a processed clip reports
	clipPollAnswers   []studioAnswer // scripted HTTP answers when polling a processed clip
	matchStatus       string         // what submitting a match reports
	matchPollStatuses []string       // what reading a match reports
	matchPollAnswers  []studioAnswer // scripted HTTP answers when polling a match
	failures          map[string]studioAnswer

	// Counters, for the tests that pace the driver.
	uploadCount int
	stemCount   int
	clipReads   int
	matchReads  int
}

// voiceUpload is one file the test S3 received.
type voiceUpload struct {
	filename string
	audio    []byte
	// field is the value of a form field that came with the file.
	field string
}

// studioAnswer is a fixed answer to a call.
type studioAnswer struct {
	status int
	body   string
}

func jsonAnswer(status int, v any) studioAnswer {
	b, _ := json.Marshal(v)
	return studioAnswer{status: status, body: string(b)}
}

// nth is the entry the n-th call of a kind gets.
func nth[T any](list []T, n int, fallback T) T {
	if len(list) == 0 {
		return fallback
	}
	if n > len(list) {
		n = len(list)
	}
	return list[n-1]
}

// newVoiceStudio starts a test Suno and a driver against it that does not
// wait between the calls the real one paces.
func newVoiceStudio(t *testing.T) (*sunoOAuthDriver, *voiceStudio) {
	t.Helper()
	s := &voiceStudio{
		bodies:      map[string]map[string]any{},
		auth:        map[string][]string{},
		maxPersonas: 3,
		matchStatus: "approved",
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	drv := newTestOAuthDriver(s.srv.URL, nil)
	drv.voiceStemDelay = time.Millisecond
	drv.voicePollEvery = time.Millisecond
	return drv, s
}

// script changes what the studio answers from now on. fn runs with the
// studio locked, so it must not call the studio's other methods.
func (s *voiceStudio) script(fn func(s *voiceStudio)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

// count returns how many calls start with prefix, e.g. "GET /api/".
func (s *voiceStudio) count(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// sent returns the last JSON body a path received.
func (s *voiceStudio) sent(path string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bodies[path]
}

// authOf returns the Authorization headers a path received.
func (s *voiceStudio) authOf(path string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auth[path]...)
}

// allCalls returns every call the studio saw, in order.
func (s *voiceStudio) allCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// uploaded returns what the S3 form carried, in order.
func (s *voiceStudio) uploaded() []voiceUpload {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]voiceUpload(nil), s.uploads...)
}

// counters returns how many of each paced call the studio saw.
func (s *voiceStudio) counters() (uploads, stems, clipReads, matchReads int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploadCount, s.stemCount, s.clipReads, s.matchReads
}

func (s *voiceStudio) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.calls = append(s.calls, r.Method+" "+r.URL.RequestURI())
	s.auth[r.URL.Path] = append(s.auth[r.URL.Path], r.Header.Get("Authorization"))
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			s.bodies[r.URL.Path] = body
		}
	}
	fixed, failing := s.failures[r.URL.Path]
	s.mu.Unlock()

	if failing {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(fixed.status)
		_, _ = w.Write([]byte(fixed.body))
		return
	}
	if r.URL.Path == "/s3/upload" {
		s.handleS3(w, r)
		return
	}
	answer := s.answer(r.URL.Path)
	if failed, ok := answer.(studioError); ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(failed.status)
		_, _ = w.Write([]byte(failed.body))
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// handleS3 takes the form POST Suno presigns. It carries no credentials.
func (s *voiceStudio) handleS3(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		http.Error(w, "unexpected credentials", http.StatusBadRequest)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	audio, _ := io.ReadAll(file)
	_ = file.Close()
	s.mu.Lock()
	s.uploads = append(s.uploads, voiceUpload{filename: hdr.Filename, audio: audio, field: r.PostFormValue("x-amz-meta-check")})
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// studioError is an answer the studio gives with an error status.
type studioError studioAnswer

// answer is the studio's reply to a Studio call.
func (s *voiceStudio) answer(path string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	sent := s.bodies[path]
	switch path {
	case "/api/persona/get-personas/":
		return map[string]any{"personas": []any{}, "voice_persona_count": s.personas, "max_voice_personas": s.maxPersonas}
	case "/api/voice-verification/phrase/":
		return map[string]string{"phrase_id": "phrase-1", "phrase_text": "请朗读这句话"}
	case "/api/uploads/audio/":
		s.uploadCount++
		return map[string]any{
			"id": "up-" + strconv.Itoa(s.uploadCount), "url": s.srv.URL + "/s3/upload",
			"fields": map[string]string{"key": "voice.wav", "Content-Type": "audio/wav", "x-amz-meta-check": "form-field"},
		}
	case "/api/uploads/audio/up-1/upload-finish/", "/api/uploads/audio/up-2/upload-finish/":
		return map[string]string{}
	case "/api/processed_clip/voice-vox-stem":
		s.stemCount++
		if a := nth(s.stemAnswers, s.stemCount, studioAnswer{}); a.status != 0 {
			return studioError(a)
		}
		out := map[string]any{
			"id": "clip-" + strconv.Itoa(s.stemCount), "status": nth(s.stemStatuses, s.stemCount, "complete"),
			"voice_recording_id": "rec-" + strconv.Itoa(s.stemCount), "source_clip_id": "src-" + strconv.Itoa(s.stemCount),
		}
		for _, k := range []string{"vocal_start_s", "vocal_end_s"} {
			if v, ok := sent[k]; ok {
				out[k] = v
			}
		}
		return out
	case "/api/processed_clip/clip-1":
		s.clipReads++
		if a := nth(s.clipPollAnswers, s.clipReads, studioAnswer{}); a.status != 0 {
			return studioError(a)
		}
		return map[string]string{"id": "clip-1", "status": nth(s.clipStatuses, s.clipReads, "complete"), "voice_recording_id": "rec-1"}
	case "/api/voice-verification/":
		return map[string]string{
			"id": "ver-1", "status": s.matchStatus,
			"voice_recording_id":        jsonStringOf(sent["voice_recording_id"]),
			"verification_recording_id": jsonStringOf(sent["verification_recording_id"]),
			"verification_prompt_text":  "请朗读这句话",
		}
	case "/api/voice-verification/ver-1":
		s.matchReads++
		if a := nth(s.matchPollAnswers, s.matchReads, studioAnswer{}); a.status != 0 {
			return studioError(a)
		}
		return map[string]string{
			"id": "ver-1", "status": nth(s.matchPollStatuses, s.matchReads, "approved"), "voice_recording_id": "rec-1",
			"verification_recording_id": "rec-2", "verification_prompt_text": "请朗读这句话",
		}
	case "/api/persona/create/":
		return map[string]any{
			"id": "persona-1", "name": sent["name"], "persona_type": "vox", "source": "random_song",
			"root_clip_id": "00000000-0000-0000-0000-000000000000", "is_owned": true,
		}
	case "/api/c/check":
		return map[string]any{"required": false}
	case "/api/generate/v2/":
		return map[string]any{
			"id":    "batch-1",
			"clips": []map[string]any{{"id": "clip-1", "status": "submitted", "created_at": "2026-11-21T00:00:00Z"}},
		}
	}
	return studioError(jsonAnswer(http.StatusNotFound, map[string]string{"detail": "Not found.", "code": "not_found"}))
}

func jsonStringOf(v any) string {
	s, _ := v.(string)
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// testWAV builds seconds of silence in the format Suno's Android voice
// recorder produces: 44.1 kHz mono 16-bit PCM.
func testWAV(seconds int) []byte {
	data := make([]byte, 44100*2*seconds)
	out := make([]byte, 0, 44+len(data))
	out = append(out, 'R', 'I', 'F', 'F')
	out = binary.LittleEndian.AppendUint32(out, uint32(36+len(data)))
	out = append(out, 'W', 'A', 'V', 'E', 'f', 'm', 't', ' ')
	out = binary.LittleEndian.AppendUint32(out, 16)
	// PCM, mono.
	out = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(out, 1), 1)
	out = binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(out, 44100), 88200)
	// Two bytes per sample, 16 bits per sample.
	out = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(out, 2), 16)
	out = append(out, 'd', 'a', 't', 'a')
	out = binary.LittleEndian.AppendUint32(out, uint32(len(data)))
	return append(out, data...)
}

// voiceRequest is a /v0/ voices request on one account.
func voiceRequest(method, path, query string, body []byte) biz.SunoUpstreamRequest {
	return biz.SunoUpstreamRequest{
		Method: method, Path: path, RawQuery: query, ContentType: "application/json", Body: body,
		AccessToken: "jwt-1", Account: &biz.SunoAccount{ID: uuid.New(), AuthType: biz.SunoAuthTypeOAuth},
	}
}

// forward sends a /v0/ request through the driver and returns the status
// and the JSON object it answered with.
func forward(t *testing.T, drv *sunoOAuthDriver, in biz.SunoUpstreamRequest) (int, map[string]any) {
	t.Helper()
	resp, err := drv.Forward(context.Background(), in)
	if err != nil {
		t.Fatalf("%s %s: %v", in.Method, in.Path, err)
	}
	var body map[string]any
	if json.Unmarshal(resp.Body, &body) != nil {
		t.Fatalf("%s %s: %d %s is not a JSON object", in.Method, in.Path, resp.StatusCode, resp.Body)
	}
	return resp.StatusCode, body
}

// wantOK fails unless the driver answered 200.
func wantOK(t *testing.T, status int, body map[string]any) {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("answer = %d %v; want 200", status, body)
	}
}

// wantStatus fails unless the driver answered status with code.
func wantStatus(t *testing.T, status int, body map[string]any, want int, code string) {
	t.Helper()
	if status != want || body["code"] != code {
		t.Fatalf("answer = %d %v; want %d %s", status, body, want, code)
	}
}

func TestOAuthDriverExtractClipVocalAndCreateClipVoicePersona(t *testing.T) {
	const clipID = "11111111-1111-1111-1111-111111111119"
	var (
		stemReq   map[string]any
		createReq map[string]any
		polls     int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/clip/"+clipID+"/vox-stem":
			_ = json.NewDecoder(r.Body).Decode(&stemReq)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":             "proc-vox-9",
				"status":         "submitted",
				"source_clip_id": clipID,
				"vocal_start_s":  0.0,
				"vocal_end_s":    20.0,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/processed_clip/proc-vox-9":
			polls++
			st := "submitted"
			if polls >= 2 {
				st = "complete"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":              "proc-vox-9",
				"status":          st,
				"source_clip_id":  clipID,
				"vocal_start_s":   0.0,
				"vocal_end_s":     20.0,
				"vocal_audio_url": "https://suno-data-uploads.s3.amazonaws.com/studio/uploads/processed_proc-vox-9_vocals.m4a",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/persona/create/":
			_ = json.NewDecoder(r.Body).Decode(&createReq)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                "studio-vox-9",
				"name":              "Song Singer",
				"description":       "Extracted from song",
				"persona_type":      "vox",
				"source":            "generated_clip",
				"root_clip_id":      clipID,
				"image_s3_id":       "https://cdn2.suno.ai/image_clip-src-9.jpeg",
				"user_input_styles": "acoustic pop",
				"vocal_start_s":     0.0,
				"vocal_end_s":       20.0,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv := newTestOAuthDriver(srv.URL, nil)
	drv.voicePollEvery = time.Millisecond

	in := biz.SunoUpstreamRequest{AccessToken: "jwt-1"}
	proc, err := drv.ExtractClipVocal(context.Background(), in, biz.SunoClipVocalRequest{
		ClipID:            clipID,
		VocalStartS:       0,
		VocalEndS:         20,
		WaitForProcessing: time.Second,
	})
	if err != nil {
		t.Fatalf("ExtractClipVocal: %v", err)
	}
	if !proc.Ready() || proc.ID != "proc-vox-9" || proc.VocalAudioURL == "" {
		t.Fatalf("ExtractClipVocal proc = %+v", proc)
	}
	if stemReq["vocal_start_s"] != float64(0) || stemReq["vocal_end_s"] != float64(20) {
		t.Fatalf("vox-stem req = %#v", stemReq)
	}

	persona, err := drv.CreateClipVoicePersona(context.Background(), in, biz.SunoCreateClipVoiceRequest{
		RootClipID:      clipID,
		VoxAudioID:      proc.ID,
		Name:            "Song Singer",
		Description:     "Extracted from song",
		UserInputStyles: "acoustic pop",
		VocalStartS:     0,
		VocalEndS:       20,
	})
	if err != nil {
		t.Fatalf("CreateClipVoicePersona: %v", err)
	}
	if createReq["persona_type"] != "vox" ||
		createReq["source"] != "library_song" ||
		createReq["is_voice_recording"] != false ||
		createReq["is_public"] != false ||
		createReq["vox_audio_id"] != "proc-vox-9" ||
		createReq["root_clip_id"] != clipID {
		t.Fatalf("create persona body = %#v", createReq)
	}
	if persona.ID != "studio-vox-9" || persona.ImageURL != "https://cdn2.suno.ai/image_clip-src-9.jpeg" || persona.RootClipID != clipID {
		t.Fatalf("persona = %+v", persona)
	}
}

// Moving a persona to the trash and back is one PUT on the persona, the
// query saying which (live-verified 2026-12-02); a 404 is passed on.
func TestOAuthDriverTrashVoicePersona(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		if strings.Contains(r.URL.Path, "gone") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"Persona not found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"p-1","is_trashed":%t}`, r.URL.Query().Get("undo") == "false")
	}))
	t.Cleanup(srv.Close)
	drv := newTestOAuthDriver(srv.URL, nil)
	ctx := context.Background()
	in := biz.SunoUpstreamRequest{AccessToken: "jwt"}

	if p, err := drv.TrashVoicePersona(ctx, in, "p-1", false); err != nil || p == nil || !p.IsTrashed {
		t.Fatalf("trash = %+v, %v; want the persona, trashed", p, err)
	}
	if p, err := drv.TrashVoicePersona(ctx, in, "p-1", true); err != nil || p == nil || p.ID != "p-1" || p.IsTrashed {
		t.Fatalf("undo = %+v, %v; want the persona back", p, err)
	}
	_, err := drv.TrashVoicePersona(ctx, in, "gone", true)
	if biz.SunoUpstreamStatus(err) != http.StatusNotFound {
		t.Fatalf("undo of a missing persona = %v; want a 404", err)
	}
	if _, err := drv.TrashVoicePersona(ctx, in, " ", false); err == nil {
		t.Fatal("a persona ID is required")
	}
	want := []string{
		"PUT /api/persona/trash-persona/p-1/?undo=false&hide=true Bearer jwt",
		"PUT /api/persona/trash-persona/p-1/?undo=true&hide=false Bearer jwt",
		"PUT /api/persona/trash-persona/gone/?undo=true&hide=false Bearer jwt",
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
}
