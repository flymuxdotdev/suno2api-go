package biz

import (
	"context"
	"errors"
)

// VoiceCloner synthesizes speech in a customer's voice from a sample of it.
// The gateway uses it for one thing: reading Suno's verification phrase
// again when a voice has to be rebuilt on another upstream account.
//
// A provider must never require a human in the loop. The first enrolment is
// always done by the customer, who reads the phrase personally; unattended
// synthesis is what makes the later rebuilds automatic.
type VoiceCloner interface {
	// Speak returns text spoken in the sample's voice, as a 44.1 kHz mono PCM
	// WAV. language is the sample's language (zh, en, ...).
	Speak(ctx context.Context, in VoiceSpeechInput) ([]byte, error)
	// Ping checks that the provider is reachable with the configured key.
	Ping(ctx context.Context) error
}

// VoiceSpeechInput is one synthesis request.
type VoiceSpeechInput struct {
	// Sample is a 44.1 kHz mono PCM WAV of the customer speaking.
	Sample []byte
	// Language of the sample; the text has to be in it too.
	Language string
	Text     string
	// ReferenceText, when set, is what the sample says. The gateway keeps
	// no transcript of a sample (a source recording is whatever the
	// customer said, a clip's sample is sung), so it is empty today; a
	// provider that clones from speech together with its words works them
	// out itself.
	ReferenceText string
}

var (
	// ErrVoiceClonerDisabled means no provider is configured.
	ErrVoiceClonerDisabled = errors.New("voice cloner is disabled")
	// ErrVoiceClonerRejected means the provider refused the sample or the
	// text for good (voiceprint check, audio quality, moderation, bad
	// credentials). Retrying the same request cannot help.
	ErrVoiceClonerRejected = errors.New("voice cloner rejected the request")
	// ErrVoiceClonerUnsupported means the provider cannot clone this voice
	// at all (its language, say). The sample is fine: the voice stays as it
	// is, and a provider that can take it rebuilds it.
	ErrVoiceClonerUnsupported = errors.New("voice cloner cannot clone this voice")
)

// AudioRangeResult is the 44.1 kHz mono 16-bit PCM WAV slice extracted from
// an uploaded source recording, together with the normalized bounds and
// content-detected file extension.
type AudioRangeResult struct {
	WAV           []byte
	StartSeconds  float64
	EndSeconds    float64
	SliceDuration float64
	DetectedExt   string
}

// AudioConverter turns an uploaded voice recording into the PCM WAV format
// Suno's Android recorder produces (44.1 kHz, mono, 16-bit).
type AudioConverter interface {
	// ToWAV converts input, named by ext (".mp3", ".m4a", ...), keeping at
	// most maxSeconds (0 keeps everything), and reports the duration of the
	// result in seconds.
	ToWAV(ctx context.Context, input []byte, ext string, maxSeconds float64) (wav []byte, duration float64, err error)
	// ToWAVRange extracts [startSeconds, endSeconds] (capped to maxSpanSeconds)
	// from input as a 44.1 kHz mono 16-bit PCM WAV without modifying input.
	// When endSeconds <= startSeconds, it keeps up to maxSpanSeconds from
	// startSeconds.
	ToWAVRange(ctx context.Context, input []byte, ext string, startSeconds, endSeconds, maxSpanSeconds float64) (*AudioRangeResult, error)
	// ToStereoWAV decodes input and encodes a full-length 16-bit PCM WAV
	// preserving its original sample rate and channel count (stereo stays stereo).
	ToStereoWAV(ctx context.Context, input []byte, ext string) ([]byte, error)
	// ToMP3 decodes input and encodes a full-length standard CBR MP3 (up to
	// 192 kbps for MPEG-1 32-48 kHz; capped per MPEG-2/2.5 at lower rates).
	ToMP3(ctx context.Context, input []byte, ext string) ([]byte, error)
}
