package biz

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"
)

func buildTestSMF(format uint16, tpq uint16, tracks ...[]byte) []byte {
	var buf bytes.Buffer
	buf.WriteString("MThd")
	_ = binary.Write(&buf, binary.BigEndian, uint32(6))
	_ = binary.Write(&buf, binary.BigEndian, format)
	_ = binary.Write(&buf, binary.BigEndian, uint16(len(tracks)))
	_ = binary.Write(&buf, binary.BigEndian, tpq)
	for _, tr := range tracks {
		buf.WriteString("MTrk")
		_ = binary.Write(&buf, binary.BigEndian, uint32(len(tr)))
		buf.Write(tr)
	}
	return buf.Bytes()
}

func appendTestVLQ(dst *bytes.Buffer, v uint64) {
	var tmp [10]byte
	n := 0
	tmp[n] = byte(v & 0x7F)
	n++
	v >>= 7
	for v > 0 {
		tmp[n] = byte((v & 0x7F) | 0x80)
		n++
		v >>= 7
	}
	for i := n - 1; i >= 0; i-- {
		dst.WriteByte(tmp[i])
	}
}

func buildMinimalTestMIDI() []byte {
	// Type 0, 480 TPQ, default 120 BPM (0.5s per quarter note): C4 -> E4 -> G4.
	var tr bytes.Buffer
	notes := []byte{60, 64, 67}
	for _, n := range notes {
		appendTestVLQ(&tr, 0)
		tr.Write([]byte{0x90, n, 100})
		appendTestVLQ(&tr, 480)
		tr.Write([]byte{0x80, n, 0})
	}
	appendTestVLQ(&tr, 0)
	tr.Write([]byte{0xFF, 0x2F, 0x00})
	return buildTestSMF(0, 480, tr.Bytes())
}

// buildOverlappingNotesMIDI creates tracksCount tracks, each holding notesPerTrack
// overlapping notes spanning durTicks at 120 BPM (480 TPQ => 960 ticks/sec).
func buildOverlappingNotesMIDI(tracksCount, notesPerTrack int, durTicks uint64) []byte {
	tracks := make([][]byte, 0, tracksCount)
	for t := 0; t < tracksCount; t++ {
		var tr bytes.Buffer
		ch := byte(t % 16)
		if ch == midiPercussionChannel {
			ch = 0
		}
		for i := 0; i < notesPerTrack; i++ {
			note := byte(36 + (i % 60))
			appendTestVLQ(&tr, 0)
			tr.Write([]byte{0x90 | ch, note, 110})
		}
		for i := 0; i < notesPerTrack; i++ {
			note := byte(36 + (i % 60))
			if i == 0 {
				appendTestVLQ(&tr, durTicks)
			} else {
				appendTestVLQ(&tr, 0)
			}
			tr.Write([]byte{0x80 | ch, note, 0})
		}
		appendTestVLQ(&tr, 0)
		tr.Write([]byte{0xFF, 0x2F, 0x00})
		tracks = append(tracks, tr.Bytes())
	}
	return buildTestSMF(1, 480, tracks...)
}

func assertValidNonSilentWAV(t *testing.T, wav []byte) (durationSec float64, peak int16) {
	t.Helper()
	if len(wav) <= 44 {
		t.Fatalf("WAV too short: %d bytes", len(wav))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid RIFF/WAVE header: %q / %q", wav[0:4], wav[8:12])
	}
	if string(wav[12:16]) != "fmt " || string(wav[36:40]) != "data" {
		t.Fatalf("invalid WAV chunks: %q / %q", wav[12:16], wav[36:40])
	}
	audioFmt := binary.LittleEndian.Uint16(wav[20:22])
	channels := binary.LittleEndian.Uint16(wav[22:24])
	sampleRate := binary.LittleEndian.Uint32(wav[24:28])
	bitsPerSample := binary.LittleEndian.Uint16(wav[34:36])
	dataSize := binary.LittleEndian.Uint32(wav[40:44])
	if audioFmt != 1 || channels != 1 || sampleRate != 44100 || bitsPerSample != 16 {
		t.Fatalf("unexpected WAV format: fmt=%d ch=%d sr=%d bits=%d", audioFmt, channels, sampleRate, bitsPerSample)
	}
	if int(dataSize) != len(wav)-44 {
		t.Fatalf("WAV data size mismatch: header=%d actual=%d", dataSize, len(wav)-44)
	}
	var maxAbs int16
	for i := 44; i+2 <= len(wav); i += 2 {
		s := int16(binary.LittleEndian.Uint16(wav[i : i+2]))
		if s == math.MinInt16 {
			maxAbs = math.MaxInt16
		} else if s < 0 && -s > maxAbs {
			maxAbs = -s
		} else if s > maxAbs {
			maxAbs = s
		}
	}
	if maxAbs < 1000 {
		t.Fatalf("WAV appears silent or too quiet: peak=%d", maxAbs)
	}
	numSamples := int(dataSize) / 2
	return float64(numSamples) / float64(sampleRate), maxAbs
}

func TestRenderMIDIToWAV_MinimalType0(t *testing.T) {
	ctx := context.Background()
	midi := buildMinimalTestMIDI()
	wav, err := RenderMIDIToWAV(ctx, midi)
	if err != nil {
		t.Fatalf("RenderMIDIToWAV failed: %v", err)
	}
	dur, _ := assertValidNonSilentWAV(t, wav)
	// 3 quarter notes at 120 BPM = 1.5s + 0.25s tail pad = ~1.75s.
	if dur < 1.5 || dur > 2.1 {
		t.Fatalf("unexpected WAV duration: %.3fs (want ~1.75s)", dur)
	}

	// Streaming writer must produce the exact same bytes and byte count.
	var streamed bytes.Buffer
	n, err := RenderMIDIToWAVStream(ctx, midi, &streamed)
	if err != nil {
		t.Fatalf("RenderMIDIToWAVStream failed: %v", err)
	}
	if n != int64(len(wav)) || !bytes.Equal(streamed.Bytes(), wav) {
		t.Fatalf("streamed WAV mismatch: n=%d len=%d want=%d", n, streamed.Len(), len(wav))
	}
}

func TestRenderMIDIToWAV_MultiTrackType1WithTempoAndRunningStatus(t *testing.T) {
	// Track 0: tempo map — 120 BPM (500000 us) at tick 0, then 60 BPM (1000000 us) at tick 480.
	var t0 bytes.Buffer
	appendTestVLQ(&t0, 0)
	t0.Write([]byte{0xFF, 0x51, 0x03, 0x07, 0xA1, 0x20}) // 500000 us
	appendTestVLQ(&t0, 480)
	t0.Write([]byte{0xFF, 0x51, 0x03, 0x0F, 0x42, 0x40}) // 1000000 us
	appendTestVLQ(&t0, 0)
	t0.Write([]byte{0xFF, 0x2F, 0x00})

	// Track 1: melody using running status and vel=0 Note Off.
	// Note 1: tick 0..480 (0.5s at 120 BPM); Note 2: tick 480..960 (1.0s at 60 BPM).
	var t1 bytes.Buffer
	appendTestVLQ(&t1, 0)
	t1.Write([]byte{0x90, 60, 110}) // C4 on
	appendTestVLQ(&t1, 480)
	t1.Write([]byte{60, 0}) // running status 0x90 vel=0 -> C4 off
	appendTestVLQ(&t1, 0)
	t1.Write([]byte{67, 100}) // G4 on
	appendTestVLQ(&t1, 480)
	t1.Write([]byte{67, 0}) // G4 off
	appendTestVLQ(&t1, 0)
	t1.Write([]byte{0xFF, 0x2F, 0x00})

	// Track 2: harmony chord on channel 1 + GM percussion on channel 9 (should be excluded).
	var t2 bytes.Buffer
	appendTestVLQ(&t2, 0)
	t2.Write([]byte{0x91, 64, 90})
	appendTestVLQ(&t2, 0)
	t2.Write([]byte{0x99, 36, 120}) // channel 9 kick drum
	appendTestVLQ(&t2, 480)
	t2.Write([]byte{0x81, 64, 0})
	appendTestVLQ(&t2, 0)
	t2.Write([]byte{0x89, 36, 0})
	appendTestVLQ(&t2, 0)
	t2.Write([]byte{0xFF, 0x2F, 0x00})

	smf := buildTestSMF(1, 480, t0.Bytes(), t1.Bytes(), t2.Bytes())
	wav, err := RenderMIDIToWAV(context.Background(), smf)
	if err != nil {
		t.Fatalf("RenderMIDIToWAV Type 1 failed: %v", err)
	}
	dur, _ := assertValidNonSilentWAV(t, wav)
	// 0.5s (120 BPM) + 1.0s (60 BPM) + 0.25s tail = ~1.75s.
	if dur < 1.5 || dur > 2.1 {
		t.Fatalf("unexpected Type 1 WAV duration: %.3fs (want ~1.75s)", dur)
	}
}

func TestRenderMIDIToWAV_ErrorsSizeLimitAndDurationCap(t *testing.T) {
	ctx := context.Background()
	if _, err := RenderMIDIToWAV(ctx, nil); err == nil {
		t.Fatal("expected error for nil MIDI")
	}
	if _, err := RenderMIDIToWAV(ctx, []byte("not a midi file")); err == nil {
		t.Fatal("expected error for invalid header")
	}

	// Oversized (> 256 KiB) MIDI must be rejected explicitly.
	oversized := make([]byte, SunoMIDIUploadMaxBytes+1)
	copy(oversized, buildMinimalTestMIDI())
	if _, err := RenderMIDIToWAV(ctx, oversized); !errors.Is(err, ErrMIDIFileTooLarge) {
		t.Fatalf("oversized err = %v; want ErrMIDIFileTooLarge", err)
	}

	// Empty track (no notes) -> ErrEmptyMIDIScore.
	var emptyTr bytes.Buffer
	appendTestVLQ(&emptyTr, 0)
	emptyTr.Write([]byte{0xFF, 0x2F, 0x00})
	if _, err := RenderMIDIToWAV(ctx, buildTestSMF(0, 480, emptyTr.Bytes())); !errors.Is(err, ErrEmptyMIDIScore) {
		t.Fatalf("empty track err = %v; want ErrEmptyMIDIScore", err)
	}

	// Very long note (300s) -> clamped to midiRenderMaxDuration (180s).
	var longTr bytes.Buffer
	appendTestVLQ(&longTr, 0)
	longTr.Write([]byte{0x90, 60, 100})
	// 600 quarter notes at 120 BPM = 300s -> 600 * 480 = 288000 ticks.
	appendTestVLQ(&longTr, 288000)
	longTr.Write([]byte{0x80, 60, 0})
	appendTestVLQ(&longTr, 0)
	longTr.Write([]byte{0xFF, 0x2F, 0x00})
	wav, err := RenderMIDIToWAV(ctx, buildTestSMF(0, 480, longTr.Bytes()))
	if err != nil {
		t.Fatalf("long MIDI render failed: %v", err)
	}
	dur, _ := assertValidNonSilentWAV(t, wav)
	if dur > midiRenderMaxDuration+0.01 {
		t.Fatalf("long MIDI duration %.2fs exceeded cap %.2fs", dur, midiRenderMaxDuration)
	}
}

func TestRenderMIDIToWAV_PolyphonyCapAndVoiceSampleBudget(t *testing.T) {
	ctx := context.Background()

	// 1. Massive short overlapping notes (20 tracks * 50 notes = 1,000 simultaneous 2s notes):
	//    polyphony cap (32) bounds synthesis so it completes rapidly without clipping.
	denseShort := buildOverlappingNotesMIDI(20, 50, 960*2)
	start := time.Now()
	wav, err := RenderMIDIToWAV(ctx, denseShort)
	if err != nil {
		t.Fatalf("denseShort failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("denseShort took %s; polyphony cap failed to bound CPU", elapsed)
	}
	assertValidNonSilentWAV(t, wav)

	// 2. Massive 180s overlapping notes (32 tracks * 50 notes = 1,600 simultaneous 180s notes):
	//    must hit ErrMIDIRenderBudgetExceeded quickly instead of burning billions of oscillator steps.
	denseLong := buildOverlappingNotesMIDI(32, 50, 960*180)
	start = time.Now()
	var sink bytes.Buffer
	_, err = RenderMIDIToWAVStream(ctx, denseLong, &sink)
	if !errors.Is(err, ErrMIDIRenderBudgetExceeded) {
		t.Fatalf("denseLong err = %v; want ErrMIDIRenderBudgetExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("denseLong took %s before hitting budget", elapsed)
	}
}

type cancelAfterNWritesWriter struct {
	limit  int
	writes int
	cancel context.CancelFunc
}

func (w *cancelAfterNWritesWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.limit {
		w.cancel()
	}
	return len(p), nil
}

func TestRenderMIDIToWAV_ContextCancelAndConcurrencyLimit(t *testing.T) {
	// 1. Already-canceled context returns immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RenderMIDIToWAV(cctx, buildMinimalTestMIDI()); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled err = %v; want context.Canceled", err)
	}

	// 2. Context canceled mid-render stops on the very next chunk without rendering full 180s.
	longMIDI := buildOverlappingNotesMIDI(1, 4, 960*180)
	midCtx, midCancel := context.WithCancel(context.Background())
	cw := &cancelAfterNWritesWriter{limit: 3, cancel: midCancel} // header + 2 chunks
	_, err := RenderMIDIToWAVStream(midCtx, longMIDI, cw)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-render cancel err = %v; want context.Canceled", err)
	}
	if cw.writes > 4 {
		t.Fatalf("expected immediate abort after cancel, got %d writes", cw.writes)
	}

	// 3. Concurrency semaphore is acquired BEFORE parsing/buffer allocation and
	//    honors ctx.Done() when all render slots are occupied (passing invalid
	//    MIDI proves parsing did not run before acquiring a slot).
	for i := 0; i < midiRenderMaxConcurrency; i++ {
		midiRenderSem <- struct{}{}
	}
	defer func() {
		for i := 0; i < midiRenderMaxConcurrency; i++ {
			<-midiRenderSem
		}
	}()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer waitCancel()
	if _, err := RenderMIDIToWAV(waitCtx, []byte("not-even-parsed-before-slot")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("semaphore wait err = %v; want context.DeadlineExceeded", err)
	}
}
