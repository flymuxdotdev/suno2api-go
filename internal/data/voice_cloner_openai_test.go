package data

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func makeTestWAVBytes(seconds float64) []byte {
	const (
		sampleRate = 44100
		channels   = 1
		bits       = 16
	)
	numSamples := int(seconds * sampleRate)
	dataSize := numSamples * channels * (bits / 8)
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*channels*(bits/8)))
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels*(bits/8)))
	_ = binary.Write(buf, binary.LittleEndian, uint16(bits))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	buf.Write(make([]byte, dataSize))
	return buf.Bytes()
}

func TestOpenAICompatibleURLNormalization(t *testing.T) {
	cases := []struct {
		raw        string
		wantSpeech string
		wantModels string
	}{
		{
			raw:        "http://127.0.0.1:8080/v1",
			wantSpeech: "http://127.0.0.1:8080/v1/audio/speech",
			wantModels: "http://127.0.0.1:8080/v1/models",
		},
		{
			raw:        "http://127.0.0.1:8080/v1/",
			wantSpeech: "http://127.0.0.1:8080/v1/audio/speech",
			wantModels: "http://127.0.0.1:8080/v1/models",
		},
		{
			raw:        "http://127.0.0.1:8080/v1/audio/speech",
			wantSpeech: "http://127.0.0.1:8080/v1/audio/speech",
			wantModels: "http://127.0.0.1:8080/v1/models",
		},
		{
			raw:        "http://192.168.1.50:9880/v1/audio/speech/",
			wantSpeech: "http://192.168.1.50:9880/v1/audio/speech",
			wantModels: "http://192.168.1.50:9880/v1/models",
		},
		{
			raw:        "https://tts.internal.local:8443",
			wantSpeech: "https://tts.internal.local:8443/audio/speech",
			wantModels: "https://tts.internal.local:8443/models",
		},
	}
	for _, tc := range cases {
		norm, err := validateVoiceProviderBaseURL(tc.raw, true)
		if err != nil {
			t.Fatalf("validateVoiceProviderBaseURL(%q): %v", tc.raw, err)
		}
		if got := openaiSpeechURL(norm); got != tc.wantSpeech {
			t.Errorf("speechURL(%q) = %q, want %q", tc.raw, got, tc.wantSpeech)
		}
		if got := openaiModelsURL(norm); got != tc.wantModels {
			t.Errorf("modelsURL(%q) = %q, want %q", tc.raw, got, tc.wantModels)
		}
	}

	for _, bad := range []string{"", "ftp://127.0.0.1:8080/v1", "http://user:pass@127.0.0.1:8080/v1", "http://127.0.0.1:8080/v1?x=1", "http://127.0.0.1:8080/v1#frag"} {
		if _, err := validateVoiceProviderBaseURL(bad, true); err == nil {
			t.Errorf("validateVoiceProviderBaseURL(%q) succeeded, want error", bad)
		}
	}
}

func TestOpenAICompatibleVoiceClonerSpeakAndPingLoopbackHTTP(t *testing.T) {
	sample := makeTestWAVBytes(1.0)
	replyAudio := makeTestWAVBytes(1.5)

	var (
		gotPath       string
		gotAuth       string
		gotReq        siliconflowSpeechRequest
		modelsStatus  = http.StatusOK
		speechGetCode = http.StatusMethodNotAllowed
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.WriteHeader(modelsStatus)
			if modelsStatus == http.StatusOK {
				_, _ = w.Write([]byte(`{"data":[{"id":"my-custom-tts"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/v1/audio/speech":
			w.WriteHeader(speechGetCode)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/audio/speech":
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(replyAudio)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Works against plain HTTP 127.0.0.1 with NO API key and base_url already ending in /audio/speech.
	cloner := NewOpenAICompatibleVoiceCloner("", srv.URL+"/v1/audio/speech", "my-custom-tts", 10*time.Second)
	if err := cloner.Ping(context.Background()); err != nil {
		t.Fatalf("Ping without API key: %v", err)
	}
	if gotPath != "/v1/models" || gotAuth != "" {
		t.Fatalf("Ping request path=%q auth=%q; want /v1/models and empty auth", gotPath, gotAuth)
	}

	wav, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{
		Sample:   sample,
		Language: "ja",
		Text:     "hello self hosted",
	})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if len(wav) < 44 || string(wav[:4]) != "RIFF" {
		t.Fatalf("Speak returned invalid WAV len=%d", len(wav))
	}
	if gotPath != "/v1/audio/speech" {
		t.Fatalf("Speak path = %q; want /v1/audio/speech (not double appended)", gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("Speak sent Authorization=%q when apiKey was empty", gotAuth)
	}
	if gotReq.Model != "my-custom-tts" || gotReq.Input != "hello self hosted" || gotReq.Voice != "" || len(gotReq.References) != 1 {
		t.Fatalf("unexpected request payload: %+v", gotReq)
	}
	wantDataURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(sample)
	if gotReq.References[0].Audio != wantDataURI {
		t.Fatal("reference audio data URI mismatch")
	}

	// 2. Optional API key is forwarded as Bearer token when set, and /models 404 falls back to /audio/speech probe.
	modelsStatus = http.StatusNotFound
	speechGetCode = http.StatusMethodNotAllowed
	clonerWithKey := NewOpenAICompatibleVoiceCloner("local-secret", srv.URL+"/v1", "my-custom-tts", 10*time.Second)
	if err := clonerWithKey.Ping(context.Background()); err != nil {
		t.Fatalf("Ping fallback to /audio/speech 405: %v", err)
	}
	if gotPath != "/v1/audio/speech" || gotAuth != "Bearer local-secret" {
		t.Fatalf("fallback Ping path=%q auth=%q", gotPath, gotAuth)
	}

	// 3. 401 maps to ErrVoiceProviderUnauthorized.
	modelsStatus = http.StatusUnauthorized
	if err := clonerWithKey.Ping(context.Background()); !errors.Is(err, biz.ErrVoiceProviderUnauthorized) {
		t.Fatalf("Ping 401 err = %v; want ErrVoiceProviderUnauthorized", err)
	}
}

func TestOpenAICompatibleVoiceClonerRejectsOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		chunk := bytes.Repeat([]byte("A"), 1<<20)
		for i := 0; i < 33; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	cloner := NewOpenAICompatibleVoiceCloner("", srv.URL+"/v1", "m", 10*time.Second)
	_, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{
		Sample: makeTestWAVBytes(0.5),
		Text:   "hello",
	})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized Speak err = %v; want too large error", err)
	}
}

func TestVoiceClonerFactoryBuildsOpenAICompatible(t *testing.T) {
	f := NewVoiceClonerFactory()
	found := false
	for _, p := range f.Providers() {
		if p.ID == biz.VoiceProviderOpenAICompatible {
			found = true
			if !p.CustomModel || !p.OptionalAPIKey || !p.RequiresBaseURL || !p.Supports("zh") || !p.Supports("ja") {
				t.Fatalf("unexpected openai_compatible provider descriptor: %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("openai_compatible missing from factory Providers()")
	}
	cloner, err := f.Build(biz.VoiceConfig{
		Provider: biz.VoiceProviderOpenAICompatible,
		BaseURL:  "http://127.0.0.1:8080/v1",
		Model:    "index-tts",
	})
	if err != nil || cloner == nil {
		t.Fatalf("Build(openai_compatible) = (%v, %v)", cloner, err)
	}
}

func TestOpenAICompatibleErrorsNeverLeakSecretOrSampleBody(t *testing.T) {
	const (
		secretKey    = "sk-ultra-secret-local-token-9999"
		sampleMarker = "SENSITIVE_SAMPLE_MARKER_BASE64"
	)

	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"echoed auth=` + secretKey + ` sample=` + sampleMarker + `"}}`))
			}))
			defer srv.Close()

			cloner := NewOpenAICompatibleVoiceCloner(secretKey, srv.URL+"/v1", "my-tts", 5*time.Second)

			pingErr := cloner.Ping(context.Background())
			if pingErr == nil {
				t.Fatalf("Ping status %d: expected error", status)
			}
			if strings.Contains(pingErr.Error(), secretKey) || strings.Contains(pingErr.Error(), sampleMarker) {
				t.Fatalf("Ping error leaked remote body: %q", pingErr.Error())
			}

			_, speakErr := cloner.Speak(context.Background(), biz.VoiceSpeechInput{
				Sample: []byte(sampleMarker),
				Text:   "hello",
			})
			if speakErr == nil {
				t.Fatalf("Speak status %d: expected error", status)
			}
			if strings.Contains(speakErr.Error(), secretKey) || strings.Contains(speakErr.Error(), sampleMarker) {
				t.Fatalf("Speak error leaked remote body: %q", speakErr.Error())
			}
		})
	}
}
