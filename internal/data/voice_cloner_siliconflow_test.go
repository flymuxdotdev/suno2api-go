package data

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// siliconflowStub is a test SiliconFlow. Every call is recorded, and
// answer decides its status and body; a body that is []byte is written as
// audio, anything else as JSON.
type siliconflowStub struct {
	mu     sync.Mutex
	srv    *httptest.Server
	calls  []siliconflowCall
	answer func(path string, body any, n int) (int, any)
	// audio is what a synthesis answers; an MP3, as IndexTTS-2 does,
	// whatever response_format asked for.
	audio []byte
}

// siliconflowSpeech is the JSON body of a synthesis request.
type siliconflowSpeech struct {
	Model      string  `json:"model"`
	Input      string  `json:"input"`
	Voice      *string `json:"voice"`
	Format     string  `json:"response_format"`
	References []struct {
		Audio string `json:"audio"`
		Text  string `json:"text"`
	} `json:"references"`
}

// siliconflowCall is one recorded call; body is a siliconflowSpeech or nil.
type siliconflowCall struct {
	path   string
	body   any
	apiKey string
	raw    string // the body as sent, for a synthesis
}

func (s *siliconflowStub) handle(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	var body any
	var callRaw string
	switch {
	case strings.HasSuffix(r.URL.Path, siliconflowSpeechPath):
		raw, _ := io.ReadAll(r.Body)
		var req siliconflowSpeech
		_ = json.Unmarshal(raw, &req)
		body = req
		callRaw = string(raw)
	}
	s.mu.Lock()
	s.calls = append(s.calls, siliconflowCall{path: r.URL.Path, body: body, apiKey: strings.TrimPrefix(auth, "Bearer "), raw: callRaw})
	n := len(s.calls)
	status, out := s.answer(r.URL.Path, body, n)
	s.mu.Unlock()
	if audio, ok := out.([]byte); ok {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.WriteHeader(status)
		_, _ = w.Write(audio)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

func (s *siliconflowStub) callsTo(path string) []siliconflowCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []siliconflowCall
	for _, c := range s.calls {
		if strings.HasSuffix(c.path, path) {
			out = append(out, c)
		}
	}
	return out
}

// testMP3 is a short clip in the format the model serves.
func testMP3(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(testDir + "/sweep-441-mono-64.mp3")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newSiliconflowStub starts a test SiliconFlow and a cloner against it.
func newSiliconflowStub(t *testing.T, answer func(path string, body any, n int) (int, any)) (*siliconflowVoiceCloner, *siliconflowStub) {
	t.Helper()
	s := &siliconflowStub{answer: answer}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	// The stub is reached by a plain client: the SSRF transport is
	// tested separately, and would refuse the stub's loopback address.
	normBase, err := validateVoiceProviderBaseURL(s.srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	cloner := &siliconflowVoiceCloner{
		apiKey:  "test-key",
		baseURL: normBase,
		model:   siliconflowDefaultModel,
		timeout: 5 * time.Second,
		http:    &http.Client{Timeout: 5 * time.Second, CheckRedirect: voiceProviderNoRedirect},
	}
	return cloner, s
}

// modelList is what GET /models answers an account given the models.
func modelList(ids ...string) map[string]any {
	data := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		data = append(data, map[string]any{"id": id})
	}
	return map[string]any{"object": "list", "data": data}
}

func referenceAudio(t *testing.T, c siliconflowCall) []byte {
	t.Helper()
	req, ok := c.body.(siliconflowSpeech)
	if !ok || len(req.References) != 1 {
		t.Fatalf("call is not a synthesis with one reference: %+v", c.body)
	}
	ref := req.References[0]
	if !strings.HasPrefix(ref.Audio, "data:audio/wav;base64,") {
		t.Fatalf("reference audio is not a WAV data URL: %.60q", ref.Audio)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ref.Audio, "data:audio/wav;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// One synthesis carries the sample as a reference with no text, and the
// MP3 the model serves comes back as the PCM WAV Suno takes.
func TestSiliconflowVoiceClonerSpeak(t *testing.T) {
	cloner, stub := newSiliconflowStub(t, func(string, any, int) (int, any) { return http.StatusOK, testMP3(t) })
	sample := testWAV(12)
	wav, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: sample, Language: "zh", Text: "请朗读这句话"})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if d, ok := wavDuration(wav); !ok || d < 0.5 {
		t.Fatalf("the answer is not the clip the provider sent, converted: ok=%v duration=%f", ok, d)
	}
	calls := stub.callsTo(siliconflowSpeechPath)
	if len(calls) != 1 {
		t.Fatalf("speech called %d times, want 1", len(calls))
	}
	call := calls[0]
	if audio := referenceAudio(t, call); string(audio) != string(sample) {
		t.Fatalf("the reference is not the sample: %d bytes", len(audio))
	}
	req := call.body.(siliconflowSpeech)
	// voice is sent, empty, as the provider's dynamic-voice examples do:
	// the key is in the JSON, which a struct decode alone cannot show.
	if req.Model != "IndexTeam/IndexTTS-2" || req.Input != "请朗读这句话" || req.Voice == nil || *req.Voice != "" ||
		req.References[0].Text != "" || len(req.References) != 1 {
		t.Fatalf("synthesis request = %+v", req)
	}
	if !strings.Contains(call.raw, `"voice":""`) || strings.Contains(call.raw, `"text"`) {
		t.Fatalf("the synthesis body is not the shape the provider takes: %s", call.raw)
	}
	if call.apiKey != "test-key" {
		t.Fatalf("the key sent = %q", call.apiKey)
	}
}

// The model's language table is the gate: a language outside it is
// refused before anything is sent, with the voice, not the sample, at fault.
func TestSiliconflowVoiceClonerRefusesWhatItCannotTake(t *testing.T) {
	cloner, stub := newSiliconflowStub(t, func(string, any, int) (int, any) { return http.StatusOK, testMP3(t) })
	for _, in := range []biz.VoiceSpeechInput{
		{Sample: testWAV(10), Language: "fr", Text: "bonjour"},
		{Sample: testWAV(10), Language: "zh"},
		{Sample: testWAV(10), Language: "zh", Text: "   "},
		{Language: "zh", Text: "请朗读这句话"},
	} {
		_, err := cloner.Speak(context.Background(), in)
		if err == nil {
			t.Fatalf("Speak(%+v) succeeded, want an error", in)
		}
		wantUnsupported := in.Language == "fr" && len(in.Sample) > 0 && strings.TrimSpace(in.Text) != ""
		if got := errors.Is(err, biz.ErrVoiceClonerUnsupported); got != wantUnsupported {
			t.Fatalf("Speak(%+v) unsupported = %v, want %v (%v)", in, got, wantUnsupported, err)
		}
	}
	// Language is matched without regard to case or space.
	if _, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(10), Language: " ZH ", Text: "请朗读这句话"}); err != nil {
		t.Fatalf("Speak with a padded language = %v", err)
	}
	if n := len(stub.callsTo(siliconflowSpeechPath)); n != 1 {
		t.Fatalf("the provider was called %d times, want the one allowed synthesis", n)
	}
}

// Nothing a provider answer says counts against the sample until a code
// is confirmed on a live account to mean that: a refusal that reads like
// one is retried like any other failure, since a voice put in error for
// good is the costlier mistake.
func TestSiliconflowVoiceClonerNoRefusalIsPermanentYet(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   any
	}{
		{"bad request", http.StatusBadRequest, map[string]any{"code": 20012, "message": "audio decode failed"}},
		{"the failure code", http.StatusInternalServerError, map[string]any{"code": 50507, "message": "Request failed: Unknown error."}},
		{"unknown model, named in the message", http.StatusNotFound, map[string]any{"code": 20012, "message": `model FunAudioLLM/CosyVoice2-0.5B not found`}},
		{"overloaded", http.StatusServiceUnavailable, map[string]any{"code": 50505, "message": "Model service overloaded."}},
		{"rate limited", http.StatusTooManyRequests, map[string]any{"message": "rate limiting"}},
		{"unauthorized", http.StatusUnauthorized, map[string]any{"code": 30014, "message": "Token is invalid."}},
		{"not json", http.StatusBadGateway, []byte("<html>bad gateway</html>")},
		{"nothing at all, as the provider fails at times", http.StatusOK, []byte("")},
		{"a few bytes", http.StatusOK, []byte{0x00, 0x01}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cloner, _ := newSiliconflowStub(t, func(string, any, int) (int, any) { return tc.status, tc.body })
			_, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(10), Language: "zh", Text: "请朗读这句话"})
			wantPermanent(t, err, false)
		})
	}
}

// A long error body is kept only in part, cut at a character boundary.
func TestSiliconflowErrorBodyIsCapped(t *testing.T) {
	e := newSiliconflowError(http.StatusBadRequest, []byte(`{"code":20012,"message":"`+strings.Repeat("x", 5000)+`"}`))
	if len(e.message) != voiceProviderMaxErrorBytes {
		t.Fatalf("error message kept %d bytes, want %d", len(e.message), voiceProviderMaxErrorBytes)
	}
	e = newSiliconflowError(http.StatusBadRequest, []byte(`{"code":20012,"message":"`+strings.Repeat("错", 1000)+`"}`))
	if !utf8.ValidString(e.message) || !strings.HasSuffix(e.message, "错") {
		t.Fatalf("a message cut mid-character: %q", e.message)
	}
	for _, bad := range []string{"https://api.siliconflow.com/v1#", "https://api.siliconflow.com/v1?"} {
		if _, err := validateVoiceProviderBaseURL(bad, false); err == nil {
			t.Fatalf("base URL %q was accepted, want it refused", bad)
		}
	}
}

// The key is checked against GET /models, which answers on either site,
// and the cloning model has to be among them.
func TestSiliconflowVoiceClonerPing(t *testing.T) {
	t.Run("a good key with the model listed passes", func(t *testing.T) {
		cloner, stub := newSiliconflowStub(t, func(string, any, int) (int, any) {
			return http.StatusOK, modelList("Qwen/Qwen3-8B", siliconflowDefaultModel)
		})
		if err := cloner.Ping(context.Background()); err != nil {
			t.Fatalf("Ping: %v", err)
		}
		calls := stub.callsTo(siliconflowModelsPath)
		if len(calls) != 1 || calls[0].apiKey != "test-key" {
			t.Fatalf("models calls = %+v", calls)
		}
	})
	t.Run("a bad key is unauthorized", func(t *testing.T) {
		cloner, _ := newSiliconflowStub(t, func(string, any, int) (int, any) {
			return http.StatusUnauthorized, map[string]any{"code": 30014, "message": "Token is invalid.", "data": nil}
		})
		err := cloner.Ping(context.Background())
		if !errors.Is(err, biz.ErrVoiceProviderUnauthorized) {
			t.Fatalf("Ping with a bad key = %v, want ErrVoiceProviderUnauthorized", err)
		}
	})
	t.Run("the model not being available to the account is not granted", func(t *testing.T) {
		cloner, _ := newSiliconflowStub(t, func(string, any, int) (int, any) {
			return http.StatusOK, modelList("Qwen/Qwen3-8B")
		})
		err := cloner.Ping(context.Background())
		if !errors.Is(err, biz.ErrVoiceProviderResourceNotGranted) || !strings.Contains(err.Error(), "IndexTTS-2") {
			t.Fatalf("Ping without the model = %v, want ErrVoiceProviderResourceNotGranted naming it", err)
		}
	})
	t.Run("a disabled model is not granted", func(t *testing.T) {
		cloner, _ := newSiliconflowStub(t, func(string, any, int) (int, any) {
			return http.StatusForbidden, map[string]any{"code": 30003, "message": "Model disabled.", "data": nil}
		})
		if err := cloner.Ping(context.Background()); !errors.Is(err, biz.ErrVoiceProviderResourceNotGranted) {
			t.Fatalf("Ping with a disabled model = %v", err)
		}
	})
	t.Run("a 200 that is not a model list is not a pass", func(t *testing.T) {
		for _, body := range []any{map[string]any{}, map[string]any{"status": false, "message": "Invalid token"}, map[string]any{"code": 30014, "message": "Token is invalid."}} {
			cloner, _ := newSiliconflowStub(t, func(string, any, int) (int, any) { return http.StatusOK, body })
			if err := cloner.Ping(context.Background()); err == nil {
				t.Fatalf("Ping over %v passed, want it refused", body)
			}
		}
	})
}

func TestSiliconflowVoiceClonerSecurity(t *testing.T) {
	t.Run("production rejects non-HTTPS baseURL", func(t *testing.T) {
		cloner := NewSiliconFlowVoiceCloner("test-key", "http://127.0.0.1:8080/v1", "", time.Second)
		if err := cloner.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "https") {
			t.Fatalf("expected https error for http baseURL, got: %v", err)
		}
	})

	t.Run("production rejects loopback via DialContext", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		cloner := NewSiliconFlowVoiceCloner("test-key", srv.URL, "", 2*time.Second)
		err := cloner.Ping(context.Background())
		if err == nil || !strings.Contains(err.Error(), "not public") {
			t.Fatalf("expected SSRF block for loopback TLS server, got: %v", err)
		}
	})

	t.Run("the key is not carried along a redirect", func(t *testing.T) {
		var leaked string
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leaked = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
		}))
		defer redirector.Close()
		_, httpCli, normBase, err := newVoiceProviderClients(redirector.URL, 2*time.Second, true)
		if err != nil {
			t.Fatal(err)
		}
		httpCli.Transport = nil
		cloner := &siliconflowVoiceCloner{apiKey: "secret-key", baseURL: normBase, model: "m", timeout: 2 * time.Second, http: httpCli}
		if err := cloner.Ping(context.Background()); err == nil {
			t.Fatal("expected redirect response to fail Ping")
		}
		if leaked != "" {
			t.Fatalf("Authorization leaked to redirect target: %q", leaked)
		}
	})

	t.Run("an error delivered with a success status is an error", func(t *testing.T) {
		cloner, _ := newSiliconflowStub(t, func(string, any, int) (int, any) {
			return http.StatusOK, map[string]any{"code": 50507, "message": "Request failed: Unknown error."}
		})
		_, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: testWAV(10), Language: "zh", Text: "请朗读这句话"})
		if err == nil || !strings.Contains(err.Error(), "50507") {
			t.Fatalf("Speak over an error body = %v, want the provider's code in the error", err)
		}
	})
}
