package data

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

// volcengineStub is a test Volcengine. What it answers is scripted through
// answer, which sees each call's path and JSON body.
type volcengineStub struct {
	mu     sync.Mutex
	srv    *httptest.Server
	calls  []stubCall
	demos  []string // the demo clips asked for
	answer func(path string, body map[string]any, n int) (int, any)
	demo   []byte // what a demo clip holds; three seconds of WAV unless set

	// url is called for where the demo clips are served from.
	url func() string
}

// registered is a voice that is ready, with a demo clip per model. The
// clips are presigned, as Volcengine serves them: a query carries the
// signature.
func (s *volcengineStub) registered() map[string]any {
	return map[string]any{
		"status": 2,
		"speaker_status": []map[string]any{
			{"model_type": 1, "demo_audio": s.url() + "/demo-1.wav?X-Tos-Algorithm=TOS4-HMAC-SHA256&X-Tos-Signature=abc"},
			{"model_type": 4, "demo_audio": s.url() + "/demo-4.wav?X-Tos-Algorithm=TOS4-HMAC-SHA256&X-Tos-Signature=def"},
		},
	}
}

// demosTaken returns the demo clips asked for.
func (s *volcengineStub) demosTaken() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.demos...)
}

type stubCall struct {
	path      string
	body      map[string]any
	apiKey    string
	requestID string
}

func (s *volcengineStub) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// A demo clip.
		s.mu.Lock()
		s.demos = append(s.demos, r.URL.Path)
		s.mu.Unlock()
		s.mu.Lock()
		demo := s.demo
		s.mu.Unlock()
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(demo)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.calls = append(s.calls, stubCall{path: r.URL.Path, body: body, apiKey: r.Header.Get("X-Api-Key"), requestID: r.Header.Get("X-Api-Request-Id")})
	n := len(s.calls)
	status, out := s.answer(r.URL.Path, body, n)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

// newVolcengineStub starts a test Volcengine whose every call answers with
// answer, and a cloner against it that does not wait between polls.
func newVolcengineStub(t *testing.T, answer func(path string, body map[string]any, n int) (int, any)) (*volcengineVoiceCloner, *volcengineStub) {
	t.Helper()
	s := &volcengineStub{answer: answer, demo: testWAV(3)}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	s.url = func() string { return s.srv.URL }
	cloner := &volcengineVoiceCloner{
		apiKey:        "test-key",
		baseURL:       strings.TrimRight(s.srv.URL, "/"),
		apiHTTP:       &http.Client{Timeout: 5 * time.Second, CheckRedirect: voiceProviderNoRedirect},
		dlHTTP:        &http.Client{Timeout: 5 * time.Second, CheckRedirect: voiceProviderNoRedirect},
		allowInsecure: true,
		pollEvery:     time.Millisecond,
		maxPolls:      volcengineMaxPollAttempts,
	}
	return cloner, s
}

func (s *volcengineStub) callsTo(path string) []stubCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []stubCall
	for _, c := range s.calls {
		if c.path == path {
			out = append(out, c)
		}
	}
	return out
}

func wantPermanent(t *testing.T, err error, want bool) {
	t.Helper()
	if err == nil {
		t.Fatal("the call succeeded; want an error")
	}
	if got := errors.Is(err, biz.ErrVoiceClonerRejected); got != want {
		t.Fatalf("sample refused = %v, want %v (%v)", got, want, err)
	}
}

// A call registers a throwaway voice with the phrase as its demo text and
// returns the demo clip, whatever the provider serves it as, as the PCM
// WAV Suno takes.
func TestVolcengineVoiceClonerSpeak(t *testing.T) {
	demo := "请朗读这句话，然后稍等片刻"
	cloner, stub := newVolcengineStub(t, nil)
	stub.answer = func(string, map[string]any, int) (int, any) { return http.StatusOK, stub.registered() }
	// The provider serves demos as MP3.
	stub.demo, _ = os.ReadFile(filepath.Join(testDir, "sweep-441-mono-64.mp3"))
	if len(stub.demo) == 0 {
		t.Fatal("the MP3 fixture is missing")
	}

	wav, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(12), Language: "en", Text: demo})
	if err != nil {
		t.Fatalf("speak: %v", err)
	}
	seconds, ok := wavDuration(wav)
	if len(wav) < 44 || !bytes.Equal(wav[0:4], []byte("RIFF")) || binary.LittleEndian.Uint16(wav[22:]) != 1 ||
		binary.LittleEndian.Uint32(wav[24:]) != 44100 || binary.LittleEndian.Uint16(wav[34:]) != 16 {
		t.Fatalf("the clip is not a 44.1 kHz mono 16-bit WAV: %d bytes", len(wav))
	}
	if !ok || seconds < 0.59 || seconds > 0.66 {
		t.Errorf("the clip is %v seconds (ok=%v); want the 0.6 s demo, give or take the codec's padding", seconds, ok)
	}

	calls := stub.callsTo(volcengineClonePath)
	if len(calls) != 1 {
		t.Fatalf("voice_clone called %d times, want 1", len(calls))
	}
	call := calls[0]
	name, _ := call.body["custom_speaker_id"].(string)
	audio, _ := call.body["audio"].(map[string]any)
	extra, _ := call.body["extra_params"].(map[string]any)
	if _, err := uuid.Parse(call.requestID); err != nil {
		t.Errorf("X-Api-Request-Id = %q; want a UUID", call.requestID)
	}
	if call.apiKey != "test-key" || call.body["speaker_id"] != "custom_speaker_id" || !regexp.MustCompile(`^sz[a-z0-9]{20}$`).MatchString(name) {
		t.Errorf("request = api key %q, speaker %v, name %q", call.apiKey, call.body["speaker_id"], name)
	}
	if audio["format"] != "wav" || audio["data"] != base64.StdEncoding.EncodeToString(testWAV(12)) {
		t.Errorf("audio = format %v, %d bytes of base64; want the sample as a WAV", audio["format"], len(audio["data"].(string)))
	}
	if call.body["language"] != float64(1) || extra["demo_text"] != demo {
		t.Errorf("language = %v, demo_text = %v; want English and the phrase", call.body["language"], extra["demo_text"])
	}
	// The demo of the newest model is the clip taken.
	if demos := stub.demosTaken(); len(demos) != 1 || demos[0] != "/demo-4.wav" {
		t.Errorf("demos = %v, want the newest model's", demos)
	}
}

// Registration that is still training is asked about until it is done, and
// the demo clip of the newest model is the one taken.
func TestVolcengineVoiceClonerWaitsForTraining(t *testing.T) {
	// The registration answers "training"; asking again answers "ready".
	cloner, stub := newVolcengineStub(t, nil)
	stub.answer = func(path string, _ map[string]any, _ int) (int, any) {
		if path == volcengineClonePath {
			training := stub.registered()
			training["status"] = 1
			return http.StatusOK, training
		}
		return http.StatusOK, stub.registered()
	}

	if _, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(12), Language: "zh", Text: "请朗读这句话"}); err != nil {
		t.Fatalf("speak: %v", err)
	}
	gets := stub.callsTo(volcengineGetVoicePath)
	if len(gets) != 1 {
		t.Fatalf("get_voice called %d times, want 1", len(gets))
	}
	clone := stub.callsTo(volcengineClonePath)[0].body
	if gets[0].body["custom_speaker_id"] != clone["custom_speaker_id"] || gets[0].body["speaker_id"] != "custom_speaker_id" {
		t.Errorf("get_voice asked about %v; want the voice that was registered as %v", gets[0].body, clone["custom_speaker_id"])
	}
}

// Only an answer that says the sample itself was refused counts against
// the voice. A provider that is out of order, out of credit or misconfigured
// must leave voices as they are.
func TestVolcengineVoiceClonerOnlySampleRefusalIsPermanent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    any
		code    int // the code the answer carries, when it names one
		refused bool
	}{
		{"voiceprint check not passed", 400, map[string]any{"code": 45001104}, 45001104, true},
		{"audio fetch failure is transient", 400, map[string]any{"code": 45001105}, 45001105, false},
		{"poor audio", 400, map[string]any{"code": 45001114}, 45001114, true},
		{"no vocals", 400, map[string]any{"code": 45001122}, 45001122, true},
		{"audio refused by moderation", 400, map[string]any{"code": 45001127}, 45001127, true},
		{"audio's words refused by moderation", 400, map[string]any{"code": 45001128}, 45001128, true},

		{"upload failed", 400, map[string]any{"code": 45001101}, 45001101, false},
		{"ASR failed", 400, map[string]any{"code": 45001102}, 45001102, false},
		{"WER check failed", 400, map[string]any{"code": 45001109}, 45001109, false},
		{"demo text refused by moderation", 400, map[string]any{"code": 45001125}, 45001125, false},
		{"training limit", 400, map[string]any{"code": 45001123}, 45001123, false},
		{"bad parameter", 400, map[string]any{"code": 45001001}, 45001001, false},
		{"service failure", 500, map[string]any{"code": 55001307}, 55001307, false},
		{"a code the docs do not list", 400, map[string]any{"code": 45009999}, 45009999, false},
		{"key rejected", 401, map[string]any{"message": "Authentication failed"}, 0, false},
		{"not allowed", 403, map[string]string{}, 0, false},
		{"rate limited", 429, map[string]string{}, 0, false},
		{"not JSON", 502, "<html>bad gateway</html>", 0, false},
		{"training failed", 200, map[string]any{"status": 3}, 0, false},
		{"never heard of it", 200, map[string]any{"status": 0}, 0, false},
		{"no demo clip", 200, map[string]any{"status": 2}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cloner, _ := newVolcengineStub(t, func(string, map[string]any, int) (int, any) { return tc.status, tc.body })
			_, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(12), Language: "zh", Text: "请朗读这句话"})
			wantPermanent(t, err, tc.refused)
			if tc.code != 0 && !strings.Contains(err.Error(), fmt.Sprintf("code %d", tc.code)) {
				t.Errorf("error %q does not name Volcengine's code %d", err, tc.code)
			}
		})
	}
}

// What the provider cannot take is refused before it is asked, and without
// counting against the voice: a language it does not speak is a gap of the
// provider, not a fault of the sample.
func TestVolcengineVoiceClonerRefusesWhatItCannotTake(t *testing.T) {
	cloner, stub := newVolcengineStub(t, nil)
	stub.answer = func(string, map[string]any, int) (int, any) { return http.StatusOK, stub.registered() }
	sample := testWAV(12)

	for _, in := range []biz.VoiceSpeechInput{
		{Sample: sample, Language: "ru", Text: "прочтите эту фразу"},
		{Sample: sample, Language: "", Text: "请朗读这句话"},
		{Sample: sample, Language: "zh", Text: "短"},
		{Sample: sample, Language: "zh", Text: strings.Repeat("长", 301)},
		{Sample: nil, Language: "zh", Text: "请朗读这句话"},
	} {
		_, err := cloner.Speak(context.Background(), in)
		wantPermanent(t, err, false)
	}
	if calls := stub.callsTo(volcengineClonePath); len(calls) != 0 {
		t.Errorf("voice_clone was called %d times with what cannot work", len(calls))
	}

	// Every language the provider documents maps to its code.
	for language, code := range volcengineLanguages {
		_, _ = cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: sample, Language: language, Text: "请朗读这句话"})
		calls := stub.callsTo(volcengineClonePath)
		if got := calls[len(calls)-1].body["language"]; got != float64(code) {
			t.Errorf("language %q was sent as %v, want %d", language, got, code)
		}
	}
}

// Ping tells a key with voice-cloning access from one that is rejected or ungranted.
func TestVolcengineVoiceClonerPing(t *testing.T) {
	cloner, stub := newVolcengineStub(t, func(path string, body map[string]any, _ int) (int, any) {
		if path != volcengineClonePath {
			t.Errorf("ping hit %q, want %q", path, volcengineClonePath)
		}
		if body["speaker_id"] != volcengineCustomSpeaker {
			t.Errorf("speaker_id = %v, want %q", body["speaker_id"], volcengineCustomSpeaker)
		}
		return http.StatusBadRequest, map[string]any{"code": 45001108, "message": "data cannot be empty"}
	})
	if err := cloner.Ping(context.Background()); err != nil {
		t.Errorf("ping with a good key: %v", err)
	}
	if len(stub.callsTo(volcengineClonePath)) != 1 {
		t.Fatalf("expected 1 call to %s, got %d", volcengineClonePath, len(stub.callsTo(volcengineClonePath)))
	}

	cloner, _ = newVolcengineStub(t, func(string, map[string]any, int) (int, any) {
		return http.StatusUnauthorized, map[string]any{"code": 45000010, "message": "Invalid X-Api-Key"}
	})
	if err := cloner.Ping(context.Background()); !errors.Is(err, biz.ErrVoiceProviderUnauthorized) {
		t.Errorf("ping with a rejected key = %v; want ErrVoiceProviderUnauthorized", err)
	}

	cloner, _ = newVolcengineStub(t, func(string, map[string]any, int) (int, any) {
		return http.StatusForbidden, map[string]any{"code": 45000030, "message": "[resource_id=volc.megatts.timbre] requested resource not granted"}
	})
	if err := cloner.Ping(context.Background()); !errors.Is(err, biz.ErrVoiceProviderResourceNotGranted) {
		t.Errorf("ping without resource grant = %v; want ErrVoiceProviderResourceNotGranted", err)
	}

	if err := NewVolcengineVoiceCloner("", "", 0).Ping(context.Background()); err == nil {
		t.Error("ping without a key succeeded")
	}
}

func TestVolcengineVoiceClonerSecurityAndPollCap(t *testing.T) {
	t.Run("production rejects non-HTTPS baseURL", func(t *testing.T) {
		cloner := NewVolcengineVoiceCloner("test-key", "http://127.0.0.1:8080", time.Second)
		if err := cloner.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "https") {
			t.Fatalf("expected https error for http baseURL, got: %v", err)
		}
	})

	t.Run("production rejects loopback/private IPs via DialContext", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		cloner := NewVolcengineVoiceCloner("test-key", srv.URL, 2*time.Second)
		err := cloner.Ping(context.Background())
		if err == nil || !strings.Contains(err.Error(), "not public") {
			t.Fatalf("expected SSRF block for loopback TLS server, got: %v", err)
		}
	})

	t.Run("a presigned demo_audio URL is accepted, a fragment is not", func(t *testing.T) {
		if _, err := validateVoiceProviderDownloadURL("https://lf3-static.bytedance.com/obj/voice/demo.wav?X-Tos-Signature=abc&X-Tos-Expires=1700000000", false); err != nil {
			t.Fatalf("a presigned https download URL was refused: %v", err)
		}
		for _, bad := range []string{"https://user:pw@host.example/demo.wav?s=1", "https://host.example/demo.wav#frag", "http://host.example/demo.wav?s=1"} {
			if _, err := validateVoiceProviderDownloadURL(bad, false); err == nil {
				t.Fatalf("download URL %q was accepted, want it refused", bad)
			}
		}
		if _, err := validateVoiceProviderBaseURL("https://openspeech.bytedance.com?x=1", false); err == nil {
			t.Fatal("a base URL with a query was accepted, want it refused")
		}
	})

	t.Run("production rejects non-HTTPS demo_audio URL", func(t *testing.T) {
		cloner := NewVolcengineVoiceCloner("test-key", "https://openspeech.bytedance.com", time.Second).(*volcengineVoiceCloner)
		if _, err := cloner.download(context.Background(), "http://example.com/demo.wav"); err == nil || !strings.Contains(err.Error(), "https") {
			t.Fatalf("expected https error for http demo_audio URL, got: %v", err)
		}
	})

	t.Run("API client does not follow redirects or leak X-Api-Key", func(t *testing.T) {
		var leakedKey string
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leakedKey = r.Header.Get("X-Api-Key")
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
		}))
		defer redirector.Close()

		cloner := &volcengineVoiceCloner{
			apiKey:        "secret-key",
			baseURL:       redirector.URL,
			apiHTTP:       &http.Client{Timeout: 2 * time.Second, CheckRedirect: voiceProviderNoRedirect},
			dlHTTP:        &http.Client{Timeout: 2 * time.Second, CheckRedirect: voiceProviderNoRedirect},
			allowInsecure: true,
			pollEvery:     time.Millisecond,
		}
		if err := cloner.Ping(context.Background()); err == nil {
			t.Fatal("expected redirect response to fail Ping")
		}
		if leakedKey != "" {
			t.Fatalf("X-Api-Key leaked to redirect target: %q", leakedKey)
		}
	})

	t.Run("download client does not follow redirects", func(t *testing.T) {
		var followed bool
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			followed = true
			_, _ = w.Write(testWAV(3))
		}))
		defer target.Close()

		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/demo.wav", http.StatusFound)
		}))
		defer redirector.Close()

		cloner := &volcengineVoiceCloner{
			apiKey:        "test-key",
			baseURL:       redirector.URL,
			apiHTTP:       &http.Client{Timeout: 2 * time.Second, CheckRedirect: voiceProviderNoRedirect},
			dlHTTP:        &http.Client{Timeout: 2 * time.Second, CheckRedirect: voiceProviderNoRedirect},
			allowInsecure: true,
		}
		if _, err := cloner.download(context.Background(), redirector.URL+"/demo.wav"); err == nil {
			t.Fatal("expected redirect on demo download to fail")
		}
		if followed {
			t.Fatal("demo download followed redirect")
		}
	})

	t.Run("training poll loop is capped", func(t *testing.T) {
		cloner, stub := newVolcengineStub(t, func(string, map[string]any, int) (int, any) {
			return http.StatusOK, map[string]any{"status": 1}
		})
		cloner.maxPolls = 3
		_, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(12), Language: "zh", Text: "请朗读这句话"})
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("expected training timeout error, got: %v", err)
		}
		if gets := stub.callsTo(volcengineGetVoicePath); len(gets) != 3 {
			t.Fatalf("get_voice called %d times, want 3", len(gets))
		}
	})

	t.Run("demo audio capped to VoiceVocalMaxSeconds", func(t *testing.T) {
		cloner, stub := newVolcengineStub(t, nil)
		stub.answer = func(string, map[string]any, int) (int, any) { return http.StatusOK, stub.registered() }
		stub.demo = testWAV(35) // 35s > 30s cap

		wav, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(12), Language: "zh", Text: "请朗读这句话"})
		if err != nil {
			t.Fatalf("speak: %v", err)
		}
		dur, ok := wavDuration(wav)
		if !ok || dur > biz.VoiceVocalMaxSeconds+0.05 {
			t.Fatalf("demo WAV duration = %.2fs (ok=%v), want <= %.0fs", dur, ok, biz.VoiceVocalMaxSeconds)
		}
	})
}
