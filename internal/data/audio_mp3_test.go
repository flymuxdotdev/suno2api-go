package data

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func decodeMP3Summary(t *testing.T, mp3Bytes []byte) (rate, channels, frames int, rms float64) {
	t.Helper()
	if got := audioFormatOf(mp3Bytes); got != formatMP3 {
		t.Fatalf("audioFormatOf(mp3Bytes) = %q, want %q", got, formatMP3)
	}
	dec, fmtDetected, err := openAudioDecoder(mp3Bytes, ".mp3")
	if err != nil {
		t.Fatalf("openAudioDecoder(.mp3): %v", err)
	}
	if fmtDetected != formatMP3 {
		t.Fatalf("detected format = %q, want %q", fmtDetected, formatMP3)
	}
	buf := make([]float64, decodeChunk)
	var sumSq float64
	var totalSamples int
	for {
		audio, rerr := dec.Read(buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			t.Fatalf("decode mp3: %v", rerr)
		}
		if len(audio.Data) > 0 {
			for _, s := range audio.Data {
				sumSq += s * s
			}
			totalSamples += len(audio.Data)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
	}
	rate, channels = dec.SampleRate(), dec.Channels()
	if channels > 0 {
		frames = totalSamples / channels
	}
	if totalSamples > 0 {
		rms = math.Sqrt(sumSq / float64(totalSamples))
	}
	return rate, channels, frames, rms
}

func makeSineWAV(sampleRate, channels int, seconds, freq float64) []byte {
	nFrames := int(float64(sampleRate) * seconds)
	samples := make([]float64, nFrames*channels)
	for i := range nFrames {
		v := 0.5 * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate))
		for c := 0; c < channels; c++ {
			samples[i*channels+c] = v
		}
	}
	return encodePCM16WAV(samples, sampleRate, channels)
}

func TestAudioConverterToMP3FromMP4Opus(t *testing.T) {
	if !mp3EncoderCompiled {
		t.Skip("built without -tags mp3lame")
	}
	// 50 RFC 6716 Opus stereo 20ms frames inside an MP4/M4A container (1.0s at 48 kHz stereo, matching Suno playback).
	pkt := []byte{0xFC, 0xFF, 0xFE}
	packets := make([][]byte, 50)
	for i := range packets {
		packets[i] = pkt
	}
	m4a := buildSyntheticOpusMP4(2, 312, packets)

	mp3Bytes, err := NewAudioConverter().ToMP3(context.Background(), m4a, ".m4a")
	if err != nil {
		t.Fatalf("ToMP3(m4a-opus): %v", err)
	}
	rate, channels, frames, _ := decodeMP3Summary(t, mp3Bytes)
	if rate != 48000 || channels != 2 {
		t.Fatalf("decoded mp3 = %d Hz %d ch; want 48000 Hz 2 ch", rate, channels)
	}
	dur := float64(frames) / float64(rate)
	if dur < 0.85 || dur > 1.20 {
		t.Fatalf("decoded duration = %.3fs; want ~1.0s", dur)
	}
}

func TestAudioConverterToMP3FromAACFixtures(t *testing.T) {
	if !mp3EncoderCompiled {
		t.Skip("built without -tags mp3lame")
	}
	if !aacCompiled {
		t.Skip("built without -tags aacfdk")
	}
	testDir := filepath.Join("testdata", "audio")
	for _, tc := range []struct {
		file         string
		wantRate     int
		wantChannels int
	}{
		{file: "sweep-441-stereo-64.m4a", wantRate: 44100, wantChannels: 2},
		{file: "sweep-16-mono-32.m4a", wantRate: 16000, wantChannels: 1},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(testDir, tc.file))
			if err != nil {
				t.Fatalf("read %s: %v", tc.file, err)
			}
			mp3Bytes, err := NewAudioConverter().ToMP3(context.Background(), raw, ".m4a")
			if err != nil {
				t.Fatalf("ToMP3(%s): %v", tc.file, err)
			}
			rate, channels, frames, rms := decodeMP3Summary(t, mp3Bytes)
			if rate != tc.wantRate || channels != tc.wantChannels {
				t.Fatalf("decoded = %d Hz %d ch; want %d Hz %d ch", rate, channels, tc.wantRate, tc.wantChannels)
			}
			if frames == 0 || rms < 0.05 {
				t.Fatalf("decoded frames=%d rms=%.4f; expected audible output", frames, rms)
			}
		})
	}
}

func TestAudioConverterToMP3ResamplesAndDownmixes(t *testing.T) {
	if !mp3EncoderCompiled {
		t.Skip("built without -tags mp3lame")
	}
	t.Run("96kHz stereo resamples to 48kHz", func(t *testing.T) {
		wav96 := makeSineWAV(96000, 2, 0.5, 440)
		mp3Bytes, err := NewAudioConverter().ToMP3(context.Background(), wav96, ".wav")
		if err != nil {
			t.Fatalf("ToMP3(96kHz): %v", err)
		}
		rate, channels, frames, rms := decodeMP3Summary(t, mp3Bytes)
		if rate != 48000 || channels != 2 {
			t.Fatalf("decoded = %d Hz %d ch; want 48000 Hz 2 ch", rate, channels)
		}
		dur := float64(frames) / float64(rate)
		if dur < 0.40 || dur > 0.65 || rms < 0.1 {
			t.Fatalf("unexpected decoded dur=%.3fs rms=%.4f", dur, rms)
		}
	})

	t.Run("4ch audio downmixes to stereo", func(t *testing.T) {
		wav4ch := makeSineWAV(44100, 4, 0.5, 440)
		mp3Bytes, err := NewAudioConverter().ToMP3(context.Background(), wav4ch, ".wav")
		if err != nil {
			t.Fatalf("ToMP3(4ch): %v", err)
		}
		rate, channels, frames, rms := decodeMP3Summary(t, mp3Bytes)
		if rate != 44100 || channels != 2 {
			t.Fatalf("decoded = %d Hz %d ch; want 44100 Hz 2 ch", rate, channels)
		}
		if frames == 0 || rms < 0.1 {
			t.Fatalf("unexpected decoded frames=%d rms=%.4f", frames, rms)
		}
	})

	t.Run("MPEG-2.5 8kHz mono clamps bitrate cleanly", func(t *testing.T) {
		if got := mp3BitRateForSampleRate(48000); got != 192000 {
			t.Fatalf("mp3BitRateForSampleRate(48000) = %d, want 192000", got)
		}
		if got := mp3BitRateForSampleRate(16000); got != 160000 {
			t.Fatalf("mp3BitRateForSampleRate(16000) = %d, want 160000", got)
		}
		if got := mp3BitRateForSampleRate(8000); got != 64000 {
			t.Fatalf("mp3BitRateForSampleRate(8000) = %d, want 64000", got)
		}
		wav8k := makeSineWAV(8000, 1, 0.5, 440)
		mp3Bytes, err := NewAudioConverter().ToMP3(context.Background(), wav8k, ".wav")
		if err != nil {
			t.Fatalf("ToMP3(8kHz): %v", err)
		}
		rate, channels, frames, rms := decodeMP3Summary(t, mp3Bytes)
		if rate != 8000 || channels != 1 || frames == 0 || rms < 0.05 {
			t.Fatalf("decoded 8kHz = %d Hz %d ch frames=%d rms=%.4f", rate, channels, frames, rms)
		}
	})
}

func TestAudioConverterToMP3RejectsInvalidAndOverLimit(t *testing.T) {
	if !mp3EncoderCompiled {
		t.Skip("built without -tags mp3lame")
	}
	conv := NewAudioConverter()

	if _, err := conv.ToMP3(context.Background(), nil, ".m4a"); err == nil {
		t.Fatal("expected error for empty input")
	}

	wavLong := makeSineWAV(44100, 2, 1.5, 440)
	if _, err := toMP3WithLimit(context.Background(), wavLong, ".wav", 1.0); err == nil {
		t.Fatal("expected error when audio exceeds transcode duration limit")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := conv.ToMP3(canceledCtx, wavLong, ".wav"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestAudioConverterToMP3WithoutBuildTag(t *testing.T) {
	if mp3EncoderCompiled {
		t.Skip("built with -tags mp3lame")
	}
	wav := makeSineWAV(44100, 2, 0.2, 440)
	if _, err := NewAudioConverter().ToMP3(context.Background(), wav, ".wav"); !errors.Is(err, errMP3EncoderNotCompiled) {
		t.Fatalf("ToMP3 without tag err = %v; want errMP3EncoderNotCompiled", err)
	}
}
