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
	// Speak returns text spoken in the sample's voice, as a 48 kHz mono PCM
	// WAV. language is the sample's language (zh, en, ...).
	Speak(ctx context.Context, in VoiceSpeechInput) ([]byte, error)
	// Ping checks that the provider is reachable with the configured key.
	Ping(ctx context.Context) error
}

// VoiceSpeechInput is one synthesis request.
type VoiceSpeechInput struct {
	// Sample is a 48 kHz mono PCM WAV of the customer speaking.
	Sample []byte
	// Language of the sample; the text has to be in it too.
	Language string
	Text     string
}

var (
	// ErrVoiceClonerDisabled means no provider is configured.
	ErrVoiceClonerDisabled = errors.New("voice cloner is disabled")
	// ErrVoiceClonerRejected means the provider refused the sample or the
	// text for good (voiceprint check, audio quality, moderation, bad
	// credentials). Retrying the same request cannot help.
	ErrVoiceClonerRejected = errors.New("voice cloner rejected the request")
)

// AudioConverter turns an uploaded voice sample into the PCM WAV Suno's
// voice recording path takes (48 kHz, mono, 16-bit).
type AudioConverter interface {
	// ToWAV converts input, named by ext (".mp3", ".m4a", ...), keeping at
	// most maxSeconds (0 keeps everything), and reports the duration of the
	// result in seconds.
	ToWAV(ctx context.Context, input []byte, ext string, maxSeconds float64) (wav []byte, duration float64, err error)
}
