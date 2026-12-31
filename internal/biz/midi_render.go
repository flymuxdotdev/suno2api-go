package biz

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
)

const (
	midiRenderSampleRate      = 44100
	midiRenderMaxDuration     = 180.0 // Hard safety cap (seconds) to bound CPU/memory.
	midiRenderReleaseSec      = 0.18
	midiRenderAttackSec       = 0.008
	midiRenderTailPadSec      = 0.25
	midiRenderMaxNotes        = 100000
	midiRenderMaxPolyphony    = 32         // Max simultaneous active voices at any sample.
	midiRenderMaxVoiceSamples = 64_000_000 // Total per-voice synthesized samples cap (~150-300ms CPU).
	midiRenderChunkSamples    = 4096       // Reusable streaming chunk size (~32 KiB float64 + 8 KiB PCM).
	midiRenderMaxConcurrency  = 2          // Process-wide cap on concurrent MIDI renders.
	midiRenderInputGain       = 0.45       // Pre-limiter mix gain so single notes stay clear.
	midiRenderSoftClipGain    = 0.88       // Soft-clipping ceiling (tanh) to keep audio clip-free.
	midiDefaultTempoUS        = 500000     // 120 BPM (microseconds per quarter note)
	midiPercussionChannel     = 9          // GM channel 10 (0-indexed)
	midiDefaultFallbackDur    = 0.5        // fallback duration (s) for unclosed notes at track end
)

var (
	// ErrEmptyMIDIScore is returned when a MIDI file contains no playable notes.
	ErrEmptyMIDIScore = errors.New("MIDI file contains no playable notes")
	// ErrMIDIFileTooLarge is returned when a MIDI input exceeds SunoMIDIUploadMaxBytes.
	ErrMIDIFileTooLarge = fmt.Errorf("MIDI file exceeds maximum size of %d bytes", SunoMIDIUploadMaxBytes)
	// ErrMIDIRenderBudgetExceeded is returned when a MIDI file exceeds the
	// synthesis voice-sample computation budget.
	ErrMIDIRenderBudgetExceeded = errors.New("MIDI file exceeds synthesis complexity budget")

	// errMIDIWAVWrite wraps writer errors during streaming WAV output so callers
	// can distinguish storage/pipe write failures from MIDI synthesis errors.
	errMIDIWAVWrite = errors.New("write rendered WAV")

	// midiRenderSem limits concurrent in-process MIDI synthesis so a burst of
	// worker tasks cannot stack CPU or memory usage.
	midiRenderSem = make(chan struct{}, midiRenderMaxConcurrency)
)

type midiHarmonicSpec struct {
	mult  float64
	amp   float64
	decay float64
}

// Warm electric-piano / piano harmonic profile: fundamental + 4 overtones
// where higher overtones decay progressively faster for a natural timbre.
var midiPianoHarmonics = [...]midiHarmonicSpec{
	{1.0, 1.00, 1.15},
	{2.0, 0.45, 1.95},
	{3.0, 0.20, 2.85},
	{4.0, 0.10, 3.80},
	{5.0, 0.04, 4.80},
}

type midiTempoEvent struct {
	tick         uint64
	usPerQuarter uint32
}

type midiNoteEvent struct {
	tick    uint64
	channel uint8
	note    uint8
	vel     uint8
	on      bool
}

type midiNoteSpan struct {
	startSec float64
	endSec   float64
	channel  uint8
	note     uint8
	vel      uint8
}

type midiTempoSegment struct {
	startTick    uint64
	startSec     float64
	usPerQuarter uint32
}

type midiNoteJob struct {
	startIdx   int
	noteOffIdx int
	endIdx     int
	note       uint8
	vel        uint8
}

type midiRenderPlan struct {
	numSamples int
	jobs       []midiNoteJob
}

func (p *midiRenderPlan) wavSize() int64 {
	return 44 + int64(p.numSamples)*2
}

type midiOscState struct {
	re, im float64
	cr, sr float64
	amp    float64
	dec    float64
}

type midiActiveVoice struct {
	startIdx   int
	noteOffIdx int
	endIdx     int
	note       uint8
	vel        uint8
	inited     bool
	nOsc       int
	oscs       [len(midiPianoHarmonics)]midiOscState
}

func (v *midiActiveVoice) initOscs(nyquist, invSR float64) {
	if v.inited {
		return
	}
	v.inited = true
	freq := 440.0 * math.Pow(2.0, (float64(v.note)-69.0)/12.0)
	velGain := 0.25 + 0.75*(float64(v.vel)/127.0)
	nOsc := 0
	for _, h := range midiPianoHarmonics {
		hf := freq * h.mult
		if hf >= nyquist {
			break
		}
		w := 2.0 * math.Pi * hf * invSR
		v.oscs[nOsc] = midiOscState{
			re:  1.0,
			im:  0.0,
			cr:  math.Cos(w),
			sr:  math.Sin(w),
			amp: h.amp * velGain,
			dec: math.Exp(-h.decay * invSR),
		}
		nOsc++
	}
	v.nOsc = nOsc
}

func acquireMIDIRenderSlot(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case midiRenderSem <- struct{}{}:
		return func() { <-midiRenderSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// RenderMIDIToWAV parses a Standard MIDI File (SMF Type 0 / Type 1) and
// offline-synthesizes it into a 44.1 kHz, mono, 16-bit PCM WAV using chunked
// streaming synthesis into a single exact-sized WAV buffer.
//
// Pure-Go WAV is produced directly with zero external dependencies (such as
// ffmpeg) because Suno's /api/uploads/audio/ endpoint accepts WAV content
// directly (live-verified via uploadAudioStream).
func RenderMIDIToWAV(ctx context.Context, midiBytes []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	release, err := acquireMIDIRenderSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	plan, err := prepareMIDIRender(midiBytes)
	if err != nil {
		return nil, err
	}
	buf := bytes.NewBuffer(make([]byte, 0, int(plan.wavSize())))
	if err := renderMIDIPlanToWAVLocked(ctx, plan, buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenderMIDIToWAVStream parses midiBytes and streams the synthesized 44.1 kHz
// mono 16-bit PCM WAV directly into w using fixed-size chunk buffers (~40 KiB
// working memory), honoring ctx cancellation and process-wide render
// concurrency limits. It returns the total bytes written on success.
func RenderMIDIToWAVStream(ctx context.Context, midiBytes []byte, w io.Writer) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	release, err := acquireMIDIRenderSlot(ctx)
	if err != nil {
		return 0, err
	}
	defer release()

	plan, err := prepareMIDIRender(midiBytes)
	if err != nil {
		return 0, err
	}
	if err := renderMIDIPlanToWAVLocked(ctx, plan, w); err != nil {
		return 0, err
	}
	return plan.wavSize(), nil
}

func prepareMIDIRender(midiBytes []byte) (*midiRenderPlan, error) {
	if len(midiBytes) > SunoMIDIUploadMaxBytes {
		return nil, ErrMIDIFileTooLarge
	}
	spans, err := parseSMFNotes(midiBytes)
	if err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, ErrEmptyMIDIScore
	}

	maxEnd := 0.0
	for _, s := range spans {
		if s.endSec > maxEnd {
			maxEnd = s.endSec
		}
	}
	totalSec := maxEnd + midiRenderTailPadSec
	if totalSec > midiRenderMaxDuration {
		totalSec = midiRenderMaxDuration
	}
	if totalSec < 0.1 {
		totalSec = 0.1
	}
	numSamples := int(math.Ceil(totalSec * midiRenderSampleRate))

	nyquist := float64(midiRenderSampleRate) * 0.48
	releaseSamples := int(math.Round(midiRenderReleaseSec * midiRenderSampleRate))

	jobs := make([]midiNoteJob, 0, len(spans))
	for _, sp := range spans {
		if sp.startSec >= totalSec {
			continue
		}
		freq := 440.0 * math.Pow(2.0, (float64(sp.note)-69.0)/12.0)
		if freq >= nyquist {
			continue
		}
		startIdx := int(sp.startSec * midiRenderSampleRate)
		if startIdx < 0 {
			startIdx = 0
		}
		if startIdx >= numSamples {
			continue
		}
		noteOffSec := sp.endSec
		if noteOffSec > totalSec {
			noteOffSec = totalSec
		}
		noteOffIdx := int(noteOffSec * midiRenderSampleRate)
		if noteOffIdx <= startIdx {
			noteOffIdx = startIdx + 1
		}
		endIdx := noteOffIdx + releaseSamples
		if endIdx > numSamples {
			endIdx = numSamples
		}
		jobs = append(jobs, midiNoteJob{
			startIdx:   startIdx,
			noteOffIdx: noteOffIdx,
			endIdx:     endIdx,
			note:       sp.note,
			vel:        sp.vel,
		})
	}
	if len(jobs) == 0 {
		return nil, ErrEmptyMIDIScore
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].startIdx != jobs[j].startIdx {
			return jobs[i].startIdx < jobs[j].startIdx
		}
		if jobs[i].noteOffIdx != jobs[j].noteOffIdx {
			return jobs[i].noteOffIdx < jobs[j].noteOffIdx
		}
		return jobs[i].note < jobs[j].note
	})

	if err := checkMIDIRenderBudget(numSamples, jobs); err != nil {
		return nil, err
	}

	return &midiRenderPlan{
		numSamples: numSamples,
		jobs:       jobs,
	}, nil
}

// checkMIDIRenderBudget simulates the polyphony-capped chunk schedule without
// running oscillators so over-budget inputs are rejected in <1 ms before
// reserving render slots or streaming to ObjectStore.
func checkMIDIRenderBudget(numSamples int, jobs []midiNoteJob) error {
	active := make([]midiNoteJob, 0, midiRenderMaxPolyphony)
	jobIdx := 0
	var totalVoiceSamples int64

	for chunkStart := 0; chunkStart < numSamples; chunkStart += midiRenderChunkSamples {
		chunkEnd := chunkStart + midiRenderChunkSamples
		if chunkEnd > numSamples {
			chunkEnd = numSamples
		}
		for jobIdx < len(jobs) && jobs[jobIdx].startIdx < chunkEnd {
			jb := jobs[jobIdx]
			jobIdx++
			if jb.endIdx <= chunkStart {
				continue
			}
			if len(active) < midiRenderMaxPolyphony {
				active = append(active, jb)
			} else {
				victim := pickMIDIJobToSteal(active, jb.startIdx)
				active[victim] = jb
			}
		}
		alive := active[:0]
		for _, jb := range active {
			if jb.endIdx <= chunkStart {
				continue
			}
			vStart := jb.startIdx
			if vStart < chunkStart {
				vStart = chunkStart
			}
			vEnd := jb.endIdx
			if vEnd > chunkEnd {
				vEnd = chunkEnd
			}
			if vStart < vEnd {
				totalVoiceSamples += int64(vEnd - vStart)
				if totalVoiceSamples > midiRenderMaxVoiceSamples {
					return ErrMIDIRenderBudgetExceeded
				}
			}
			if jb.endIdx > chunkEnd {
				alive = append(alive, jb)
			}
		}
		active = alive
	}
	return nil
}

func pickMIDIJobToSteal(active []midiNoteJob, atSample int) int {
	victim := -1
	for i := range active {
		if atSample >= active[i].noteOffIdx {
			if victim == -1 || active[i].startIdx < active[victim].startIdx {
				victim = i
			}
		}
	}
	if victim >= 0 {
		return victim
	}
	victim = 0
	for i := 1; i < len(active); i++ {
		if active[i].startIdx < active[victim].startIdx {
			victim = i
		}
	}
	return victim
}

func renderMIDIPlanToWAVLocked(ctx context.Context, plan *midiRenderPlan, w io.Writer) error {
	if err := writePCM16MonoWAVHeader(w, plan.numSamples, midiRenderSampleRate); err != nil {
		return fmt.Errorf("%w: %w", errMIDIWAVWrite, err)
	}

	var (
		mixBuf            [midiRenderChunkSamples]float64
		pcmBuf            [midiRenderChunkSamples * 2]byte
		active            = make([]midiActiveVoice, 0, midiRenderMaxPolyphony)
		jobIdx            int
		totalVoiceSamples int64
	)

	nyquist := float64(midiRenderSampleRate) * 0.48
	invSR := 1.0 / float64(midiRenderSampleRate)
	attackSamples := int(math.Round(midiRenderAttackSec * midiRenderSampleRate))
	releaseSamples := int(math.Round(midiRenderReleaseSec * midiRenderSampleRate))

	for chunkStart := 0; chunkStart < plan.numSamples; chunkStart += midiRenderChunkSamples {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunkEnd := chunkStart + midiRenderChunkSamples
		if chunkEnd > plan.numSamples {
			chunkEnd = plan.numSamples
		}
		chunkLen := chunkEnd - chunkStart
		clear(mixBuf[:chunkLen])

		// Admit notes starting before chunkEnd, enforcing max active polyphony
		// via voice stealing (preferring releasing voices, then oldest voices).
		for jobIdx < len(plan.jobs) && plan.jobs[jobIdx].startIdx < chunkEnd {
			jb := plan.jobs[jobIdx]
			jobIdx++
			if jb.endIdx <= chunkStart {
				continue
			}
			voice := midiActiveVoice{
				startIdx:   jb.startIdx,
				noteOffIdx: jb.noteOffIdx,
				endIdx:     jb.endIdx,
				note:       jb.note,
				vel:        jb.vel,
			}
			if len(active) < midiRenderMaxPolyphony {
				active = append(active, voice)
			} else {
				victim := pickMIDIVoiceToSteal(active, jb.startIdx)
				active[victim] = voice
			}
		}

		// Synthesize active voices into the small reusable chunk buffer.
		alive := active[:0]
		for vi := range active {
			v := &active[vi]
			if v.endIdx <= chunkStart {
				continue
			}
			vStart := v.startIdx
			if vStart < chunkStart {
				vStart = chunkStart
			}
			vEnd := v.endIdx
			if vEnd > chunkEnd {
				vEnd = chunkEnd
			}
			if vStart < vEnd {
				totalVoiceSamples += int64(vEnd - vStart)
				if totalVoiceSamples > midiRenderMaxVoiceSamples {
					return ErrMIDIRenderBudgetExceeded
				}
				v.initOscs(nyquist, invSR)
				for i := vStart; i < vEnd; i++ {
					env := 1.0
					rel := i - v.startIdx
					if rel < attackSamples && attackSamples > 0 {
						env = float64(rel) / float64(attackSamples)
					}
					if i >= v.noteOffIdx && releaseSamples > 0 {
						r := float64(i-v.noteOffIdx) / float64(releaseSamples)
						if r >= 1.0 {
							break
						}
						fade := 1.0 - r
						env *= fade * fade
					}
					sample := 0.0
					for k := 0; k < v.nOsc; k++ {
						o := &v.oscs[k]
						sample += o.im * o.amp
						nextRe := o.re*o.cr - o.im*o.sr
						nextIm := o.re*o.sr + o.im*o.cr
						o.re, o.im = nextRe, nextIm
						o.amp *= o.dec
					}
					mixBuf[i-chunkStart] += sample * env
				}
			}
			if v.endIdx > chunkEnd {
				alive = append(alive, *v)
			}
		}
		active = alive

		// Soft-limit and encode chunk directly to 16-bit little-endian PCM.
		for i := 0; i < chunkLen; i++ {
			v := midiRenderSoftClipGain * math.Tanh(mixBuf[i]*midiRenderInputGain)
			if v > 1.0 {
				v = 1.0
			} else if v < -1.0 {
				v = -1.0
			}
			binary.LittleEndian.PutUint16(pcmBuf[i*2:], uint16(int16(math.Round(v*32767.0))))
		}
		if _, err := w.Write(pcmBuf[:chunkLen*2]); err != nil {
			return fmt.Errorf("%w: %w", errMIDIWAVWrite, err)
		}
	}
	return nil
}

func pickMIDIVoiceToSteal(active []midiActiveVoice, atSample int) int {
	victim := -1
	for i := range active {
		if atSample >= active[i].noteOffIdx {
			if victim == -1 || active[i].startIdx < active[victim].startIdx {
				victim = i
			}
		}
	}
	if victim >= 0 {
		return victim
	}
	victim = 0
	for i := 1; i < len(active); i++ {
		if active[i].startIdx < active[victim].startIdx {
			victim = i
		}
	}
	return victim
}

func writePCM16MonoWAVHeader(w io.Writer, numSamples, sampleRate int) error {
	dataSize := uint32(numSamples * 2)
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataSize)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)                    // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 1)                    // Mono
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))   // SampleRate
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*2)) // ByteRate
	binary.LittleEndian.PutUint16(hdr[32:34], 2)                    // BlockAlign
	binary.LittleEndian.PutUint16(hdr[34:36], 16)                   // BitsPerSample
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)
	_, err := w.Write(hdr[:])
	return err
}

func parseSMFNotes(data []byte) ([]midiNoteSpan, error) {
	if len(data) < 14 || string(data[0:4]) != "MThd" {
		return nil, errors.New("invalid MIDI header: missing MThd")
	}
	headerLen := int(binary.BigEndian.Uint32(data[4:8]))
	if headerLen < 6 || 8+headerLen > len(data) {
		return nil, errors.New("invalid MIDI header length")
	}
	format := binary.BigEndian.Uint16(data[8:10])
	if format > 2 {
		return nil, fmt.Errorf("unsupported MIDI format %d", format)
	}
	division := binary.BigEndian.Uint16(data[12:14])
	var (
		isSMPTE        bool
		tpq            uint16
		ticksPerSecond float64
	)
	if division&0x8000 != 0 {
		isSMPTE = true
		fps := float64(-int8(division >> 8))
		if fps == 29 {
			fps = 29.97
		}
		tpf := float64(division & 0xFF)
		if fps <= 0 || tpf <= 0 {
			return nil, errors.New("invalid MIDI SMPTE division")
		}
		ticksPerSecond = fps * tpf
	} else {
		tpq = division
		if tpq == 0 {
			return nil, errors.New("invalid MIDI ticks-per-quarter division")
		}
	}

	var tempos []midiTempoEvent
	var tracks [][]midiNoteEvent

	pos := 8 + headerLen
	for pos+8 <= len(data) {
		tag := string(data[pos : pos+4])
		chunkLen := int(binary.BigEndian.Uint32(data[pos+4 : pos+8]))
		pos += 8
		if chunkLen < 0 || pos+chunkLen > len(data) {
			return nil, errors.New("truncated MIDI chunk")
		}
		chunk := data[pos : pos+chunkLen]
		pos += chunkLen
		if tag != "MTrk" {
			continue
		}
		evts, trTempos, err := parseSMFTrack(chunk)
		if err != nil {
			return nil, err
		}
		tempos = append(tempos, trTempos...)
		if len(evts) > 0 {
			tracks = append(tracks, evts)
		}
	}

	tempoSegs := buildTempoSegments(tempos, tpq)
	tickToSec := func(tick uint64) float64 {
		if isSMPTE {
			return float64(tick) / ticksPerSecond
		}
		return midiTickToSeconds(tick, tempoSegs, tpq)
	}

	var allSpans []midiNoteSpan
	hasMelodic := false
	for _, evts := range tracks {
		type noteKey struct {
			ch   uint8
			note uint8
		}
		type openNote struct {
			startTick uint64
			vel       uint8
		}
		active := make(map[noteKey]openNote)
		var lastTick uint64

		for _, ev := range evts {
			if ev.tick > lastTick {
				lastTick = ev.tick
			}
			key := noteKey{ch: ev.channel, note: ev.note}
			if ev.on && ev.vel > 0 {
				if prev, ok := active[key]; ok {
					start := tickToSec(prev.startTick)
					end := tickToSec(ev.tick)
					if end > start && start < midiRenderMaxDuration {
						if end > midiRenderMaxDuration {
							end = midiRenderMaxDuration
						}
						allSpans = append(allSpans, midiNoteSpan{
							startSec: start,
							endSec:   end,
							channel:  ev.channel,
							note:     ev.note,
							vel:      prev.vel,
						})
						if ev.channel != midiPercussionChannel {
							hasMelodic = true
						}
					}
				}
				active[key] = openNote{startTick: ev.tick, vel: ev.vel}
			} else if prev, ok := active[key]; ok {
				delete(active, key)
				start := tickToSec(prev.startTick)
				end := tickToSec(ev.tick)
				if end > start && start < midiRenderMaxDuration {
					if end > midiRenderMaxDuration {
						end = midiRenderMaxDuration
					}
					allSpans = append(allSpans, midiNoteSpan{
						startSec: start,
						endSec:   end,
						channel:  ev.channel,
						note:     ev.note,
						vel:      prev.vel,
					})
					if ev.channel != midiPercussionChannel {
						hasMelodic = true
					}
				}
			}
			if len(allSpans) >= midiRenderMaxNotes {
				break
			}
		}

		// Close any notes left open at end of track.
		for key, prev := range active {
			if len(allSpans) >= midiRenderMaxNotes {
				break
			}
			start := tickToSec(prev.startTick)
			if start >= midiRenderMaxDuration {
				continue
			}
			end := tickToSec(lastTick)
			if end <= start {
				end = start + midiDefaultFallbackDur
			}
			if end > midiRenderMaxDuration {
				end = midiRenderMaxDuration
			}
			allSpans = append(allSpans, midiNoteSpan{
				startSec: start,
				endSec:   end,
				channel:  key.ch,
				note:     key.note,
				vel:      prev.vel,
			})
			if key.ch != midiPercussionChannel {
				hasMelodic = true
			}
		}
	}

	// Exclude GM percussion channel (ch 9) when melodic channels exist so drum
	// hits are not rendered as low-register piano notes.
	if hasMelodic {
		filtered := allSpans[:0]
		for _, sp := range allSpans {
			if sp.channel != midiPercussionChannel {
				filtered = append(filtered, sp)
			}
		}
		allSpans = filtered
	}
	return allSpans, nil
}

func parseSMFTrack(chunk []byte) ([]midiNoteEvent, []midiTempoEvent, error) {
	var (
		events        []midiNoteEvent
		tempos        []midiTempoEvent
		pos           int
		tick          uint64
		runningStatus byte
	)
	for pos < len(chunk) {
		delta, next, err := readMIDIVLQ(chunk, pos)
		if err != nil {
			return nil, nil, err
		}
		pos = next
		tick += delta
		if pos >= len(chunk) {
			break
		}

		b := chunk[pos]
		var status byte
		if b&0x80 != 0 {
			status = b
			pos++
			if status < 0xF0 {
				runningStatus = status
			} else {
				runningStatus = 0
			}
		} else {
			if runningStatus == 0 {
				return nil, nil, errors.New("invalid MIDI track: data byte without running status")
			}
			status = runningStatus
		}

		switch {
		case status == 0xFF: // Meta event
			if pos >= len(chunk) {
				return nil, nil, errors.New("truncated MIDI meta event")
			}
			metaType := chunk[pos]
			pos++
			metaLen, nextPos, err := readMIDIVLQ(chunk, pos)
			if err != nil {
				return nil, nil, err
			}
			pos = nextPos
			if metaLen > uint64(len(chunk)-pos) {
				return nil, nil, errors.New("truncated MIDI meta payload")
			}
			payload := chunk[pos : pos+int(metaLen)]
			pos += int(metaLen)
			if metaType == 0x2F { // End of Track
				return events, tempos, nil
			}
			if metaType == 0x51 && len(payload) == 3 { // Set Tempo
				us := uint32(payload[0])<<16 | uint32(payload[1])<<8 | uint32(payload[2])
				if us > 0 {
					tempos = append(tempos, midiTempoEvent{tick: tick, usPerQuarter: us})
				}
			}

		case status == 0xF0 || status == 0xF7: // SysEx
			sysLen, nextPos, err := readMIDIVLQ(chunk, pos)
			if err != nil {
				return nil, nil, err
			}
			pos = nextPos
			if sysLen > uint64(len(chunk)-pos) {
				return nil, nil, errors.New("truncated MIDI sysex payload")
			}
			pos += int(sysLen)

		case status >= 0xF1: // System common / realtime
			switch status {
			case 0xF1, 0xF3:
				pos++
			case 0xF2:
				pos += 2
			}
			if pos > len(chunk) {
				return nil, nil, errors.New("truncated MIDI system message")
			}

		default: // Channel message (0x80..0xEF)
			kind := status & 0xF0
			ch := status & 0x0F
			switch kind {
			case 0x80, 0x90: // Note Off / Note On
				if pos+2 > len(chunk) {
					return nil, nil, errors.New("truncated MIDI note event")
				}
				note := chunk[pos] & 0x7F
				vel := chunk[pos+1] & 0x7F
				pos += 2
				events = append(events, midiNoteEvent{
					tick:    tick,
					channel: ch,
					note:    note,
					vel:     vel,
					on:      kind == 0x90 && vel > 0,
				})
			case 0xA0, 0xB0, 0xE0: // 2-byte channel messages
				if pos+2 > len(chunk) {
					return nil, nil, errors.New("truncated MIDI channel event")
				}
				pos += 2
			case 0xC0, 0xD0: // 1-byte channel messages
				if pos+1 > len(chunk) {
					return nil, nil, errors.New("truncated MIDI channel event")
				}
				pos++
			}
		}
	}
	return events, tempos, nil
}

func readMIDIVLQ(buf []byte, pos int) (uint64, int, error) {
	var val uint64
	for i := 0; i < 4; i++ {
		if pos >= len(buf) {
			return 0, pos, errors.New("truncated MIDI variable-length quantity")
		}
		b := buf[pos]
		pos++
		val = (val << 7) | uint64(b&0x7F)
		if b&0x80 == 0 {
			return val, pos, nil
		}
	}
	return 0, pos, errors.New("invalid MIDI variable-length quantity")
}

func buildTempoSegments(tempos []midiTempoEvent, tpq uint16) []midiTempoSegment {
	if len(tempos) == 0 || tpq == 0 {
		return []midiTempoSegment{{startTick: 0, startSec: 0, usPerQuarter: midiDefaultTempoUS}}
	}
	sort.SliceStable(tempos, func(i, j int) bool {
		return tempos[i].tick < tempos[j].tick
	})
	segs := make([]midiTempoSegment, 0, len(tempos)+1)
	segs = append(segs, midiTempoSegment{startTick: 0, startSec: 0, usPerQuarter: midiDefaultTempoUS})
	for _, t := range tempos {
		last := &segs[len(segs)-1]
		if t.tick == last.startTick {
			last.usPerQuarter = t.usPerQuarter
			continue
		}
		dt := float64(t.tick-last.startTick) * (float64(last.usPerQuarter) / 1e6) / float64(tpq)
		segs = append(segs, midiTempoSegment{
			startTick:    t.tick,
			startSec:     last.startSec + dt,
			usPerQuarter: t.usPerQuarter,
		})
	}
	return segs
}

func midiTickToSeconds(tick uint64, segs []midiTempoSegment, tpq uint16) float64 {
	idx := sort.Search(len(segs), func(i int) bool {
		return segs[i].startTick > tick
	}) - 1
	if idx < 0 {
		idx = 0
	}
	seg := segs[idx]
	return seg.startSec + float64(tick-seg.startTick)*(float64(seg.usPerQuarter)/1e6)/float64(tpq)
}
