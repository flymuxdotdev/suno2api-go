package data

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// TestSiliconflowVoiceClonerLive runs the cloner against the real
// provider with the key in SILICONFLOW_LIVE_KEY, cloning the sample in
// SILICONFLOW_LIVE_SAMPLE (any audio the converter reads) and writing the
// phrase it synthesizes to siliconflow-live.wav under the test's working
// directory, to listen to. It is skipped without the key.
//
//	SILICONFLOW_LIVE_KEY=sk-... SILICONFLOW_LIVE_SAMPLE=/path/voice.mp3 \
//	  go test ./internal/data -run TestSiliconflowVoiceClonerLive -v
//
// On a machine behind a TUN proxy in fake-IP mode (every name resolves
// into 198.18.0.0/15), the production transport refuses the provider as
// non-public, as it should. SILICONFLOW_LIVE_ALLOW_FAKEIP=1 reaches it
// with a plain client instead, for this test only.
func TestSiliconflowVoiceClonerLive(t *testing.T) {
	key, samplePath := os.Getenv("SILICONFLOW_LIVE_KEY"), os.Getenv("SILICONFLOW_LIVE_SAMPLE")
	if key == "" || samplePath == "" {
		t.Skip("set SILICONFLOW_LIVE_KEY and SILICONFLOW_LIVE_SAMPLE to run against the provider")
	}
	raw, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatal(err)
	}
	// The sample as the gateway keeps it: 44.1 kHz mono PCM WAV.
	sample, dur, err := (audioConverter{}).ToWAV(context.Background(), raw, "", biz.VoiceVocalMaxSeconds)
	if err != nil {
		t.Fatalf("convert the sample: %v", err)
	}
	cloner := NewSiliconFlowVoiceCloner(key, os.Getenv("SILICONFLOW_LIVE_BASE"), os.Getenv("SILICONFLOW_LIVE_MODEL"), 2*time.Minute)
	if os.Getenv("SILICONFLOW_LIVE_ALLOW_FAKEIP") == "1" {
		c := cloner.(*siliconflowVoiceCloner)
		c.http = &http.Client{Timeout: 2 * time.Minute, CheckRedirect: voiceProviderNoRedirect}
	}

	start := time.Now()
	if err := cloner.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	t.Logf("Ping ok in %s", time.Since(start).Round(time.Millisecond))

	for _, tc := range []struct{ language, text string }{
		{"zh", "请朗读这句话，然后稍等片刻，我们会验证你的声音。"},
		{"en", "Please read this sentence aloud, then wait a moment while we check your voice."},
	} {
		start := time.Now()
		wav, err := cloner.Speak(context.Background(), biz.VoiceSpeechInput{Sample: sample, Language: tc.language, Text: tc.text})
		if err != nil {
			t.Fatalf("Speak(%s): %v", tc.language, err)
		}
		out, ok := wavDuration(wav)
		t.Logf("Speak(%s): %s, sample %s -> phrase %s (%d bytes)", tc.language, time.Since(start).Round(time.Millisecond), time.Duration(dur*float64(time.Second)).Round(time.Millisecond), time.Duration(out*float64(time.Second)).Round(time.Millisecond), len(wav))
		if !ok || out < 1 || out > biz.VoiceVocalMaxSeconds {
			t.Fatalf("Speak(%s): the phrase is %.2fs long", tc.language, out)
		}
		if err := os.WriteFile("siliconflow-live-"+tc.language+".wav", wav, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
