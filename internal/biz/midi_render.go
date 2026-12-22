package biz

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
)

const (
	midiRenderSampleRate   = 44100
	midiRenderMaxDuration  = 180.0 // Hard safety cap (seconds) to bound CPU/memory.
	midiRenderReleaseSec   = 0.18
	midiRenderAttackSec    = 0.008
	midiRenderTailPadSec   = 0.25
	midiRenderMaxNotes     = 100000
	midiDefaultTempoUS     = 500000 // 120 BPM (microseconds per quarter note)
	midiPercussionChannel  = 9      // GM channel 10 (0-indexed)
	midiDefaultFallbackDur = 0.5    // fallback duration (s) for unclosed notes at track end
)

// ErrEmptyMIDIScore is returned when a MIDI file contains no playable notes.
var ErrEmptyMIDIScore = errors.New("MIDI file contains no playable notes")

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

// RenderMIDIToWAV parses a Standard MIDI File (SMF Type 0 / Type 1) and
// offline-synthesizes it into a 44.1 kHz, mono, 16-bit PCM WAV using warm
// electric-piano / piano additive harmonics with a natural envelope.
//
// Pure-Go WAV is produced directly with zero external dependencies (such as
// ffmpeg) because Suno's /api/uploads/audio/ endpoint accepts WAV content
// directly (live-verified via uploadAudioStream).
func RenderMIDIToWAV(midiBytes []byte) ([]byte, error) {
	spans, err := parseSMFNotes(midiBytes)
	if err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, ErrEmptyMIDIScore
	}

	// Determine total render length (clamped to midiRenderMaxDuration).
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
	mix := make([]float64, numSamples)

	// Warm electric-piano / piano harmonic profile: fundamental + 4 overtones
	// where higher overtones decay progressively faster for a natural timbre.
	harmonics := [...]struct {
		mult  float64
		amp   float64
		decay float64
	}{
		{1.0, 1.00, 1.15},
		{2.0, 0.45, 1.95},
		{3.0, 0.20, 2.85},
		{4.0, 0.10, 3.80},
		{5.0, 0.04, 4.80},
	}
	nyquist := float64(midiRenderSampleRate) * 0.48
	invSR := 1.0 / float64(midiRenderSampleRate)
	attackSamples := int(math.Round(midiRenderAttackSec * midiRenderSampleRate))
	releaseSamples := int(math.Round(midiRenderReleaseSec * midiRenderSampleRate))

	for _, sp := range spans {
		if sp.startSec >= totalSec {
			continue
		}
		startIdx := int(sp.startSec * midiRenderSampleRate)
		if startIdx < 0 {
			startIdx = 0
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

		freq := 440.0 * math.Pow(2.0, (float64(sp.note)-69.0)/12.0)
		velGain := 0.25 + 0.75*(float64(sp.vel)/127.0)

		// Precompute complex-rotation oscillators and per-sample exponential
		// decay multipliers for each active harmonic below Nyquist.
		type oscState struct {
			re, im float64
			cr, sr float64
			amp    float64
			dec    float64
		}
		var oscs [len(harmonics)]oscState
		nOsc := 0
		for _, h := range harmonics {
			hf := freq * h.mult
			if hf >= nyquist {
				break
			}
			w := 2.0 * math.Pi * hf * invSR
			oscs[nOsc] = oscState{
				re:  1.0,
				im:  0.0,
				cr:  math.Cos(w),
				sr:  math.Sin(w),
				amp: h.amp * velGain,
				dec: math.Exp(-h.decay * invSR),
			}
			nOsc++
		}
		if nOsc == 0 {
			continue
		}

		for i := startIdx; i < endIdx; i++ {
			env := 1.0
			rel := i - startIdx
			if rel < attackSamples && attackSamples > 0 {
				env = float64(rel) / float64(attackSamples)
			}
			if i >= noteOffIdx && releaseSamples > 0 {
				r := float64(i-noteOffIdx) / float64(releaseSamples)
				if r >= 1.0 {
					break
				}
				// Smooth quadratic fade-out to prevent note-off clicks.
				fade := 1.0 - r
				env *= fade * fade
			}

			sample := 0.0
			for k := 0; k < nOsc; k++ {
				o := &oscs[k]
				sample += o.im * o.amp
				nextRe := o.re*o.cr - o.im*o.sr
				nextIm := o.re*o.sr + o.im*o.cr
				o.re, o.im = nextRe, nextIm
				o.amp *= o.dec
			}
			mix[i] += sample * env
		}
	}

	// Peak-normalize to 0.88 full scale so Suno receives consistent, clip-free audio.
	peak := 0.0
	for _, v := range mix {
		if a := math.Abs(v); a > peak {
			peak = a
		}
	}
	if peak == 0 {
		return nil, ErrEmptyMIDIScore
	}
	scale := 0.88 / peak

	return encodePCM16MonoWAV(mix, scale, midiRenderSampleRate), nil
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

func encodePCM16MonoWAV(samples []float64, scale float64, sampleRate int) []byte {
	dataSize := len(samples) * 2
	var buf bytes.Buffer
	buf.Grow(44 + dataSize)

	// RIFF header
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")

	// fmt chunk (PCM, mono, 16-bit)
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))            // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))            // Mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))   // SampleRate
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2)) // ByteRate
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))            // BlockAlign
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))           // BitsPerSample

	// data chunk
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))

	pcm := make([]byte, dataSize)
	for i, s := range samples {
		v := s * scale
		if v > 1.0 {
			v = 1.0
		} else if v < -1.0 {
			v = -1.0
		}
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(int16(math.Round(v*32767.0))))
	}
	buf.Write(pcm)
	return buf.Bytes()
}
