package data

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

const (
	sunoMIDIMaxBytes        = 262144 // 256 KiB, matching Suno Studio's MIDI upload limit
	midiTicksPerQuarter     = 480
	midiMicrosPerQuarter120 = 500000 // 120 BPM => 960 ticks/sec
	midiTicksPerSecond      = float64(midiTicksPerQuarter) * 1e6 / float64(midiMicrosPerQuarter120)
)

var _ biz.SunoMIDIDriver = (*sunoOAuthDriver)(nil)

type sunoMIDIUploadSessionRecord struct {
	ID        string `json:"id"`
	ObjectKey string `json:"object_key"`
	Ext       string `json:"ext"`
	ExpiresAt string `json:"expires_at"`
}

type studioMIDIResponse struct {
	State       string                 `json:"state"`
	Instruments []studioMIDIInstrument `json:"instruments"`
}

type studioMIDIInstrument struct {
	Name    string           `json:"name"`
	Program int              `json:"program"`
	IsDrum  bool             `json:"is_drum"`
	Notes   []studioMIDINote `json:"notes"`
}

type studioMIDINote struct {
	Pitch    int     `json:"pitch"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Velocity float64 `json:"velocity"`
}

// TranscribeMIDI implements biz.SunoMIDIDriver for asynchronous MIDI tasks:
// polls GET /api/gen/{clipID}/midi, encodes the returned note tracks into a
// Standard MIDI File, and stores it in local ObjectStore.
func (d *sunoOAuthDriver) TranscribeMIDI(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoMIDITranscriptionResult, error) {
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var resp studioMIDIResponse
	midiPath := "/api/gen/" + url.PathEscape(clipID) + "/midi"
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, midiPath, in.AccessToken, nil, &resp)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, voiceUpstreamError(status, raw)
	}

	state := strings.ToLower(strings.TrimSpace(resp.State))
	switch state {
	case "running", "processing", "queued", "pending", "submitted":
		return &biz.SunoMIDITranscriptionResult{
			Status:  "processing",
			Message: "MIDI transcription is in progress.",
		}, nil
	case "error", "failed":
		return &biz.SunoMIDITranscriptionResult{
			Status:  "failed",
			Message: "MIDI transcription failed.",
		}, nil
	case "complete", "completed", "succeeded", "success":
		// Ready for encoding below.
	case "":
		hasNotes := false
		for _, inst := range resp.Instruments {
			if len(inst.Notes) > 0 {
				hasNotes = true
				break
			}
		}
		if !hasNotes {
			return nil, &biz.SunoUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    "MIDI transcription response is incomplete",
			}
		}
	default:
		// Any unrecognized non-empty state (e.g. "postprocessing") must keep
		// polling instead of writing a potentially partial or empty MIDI file.
		return &biz.SunoMIDITranscriptionResult{
			Status:  "processing",
			Message: "MIDI transcription is in progress.",
		}, nil
	}

	if d.store == nil {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "storage_unavailable",
			Message:    "Object storage is not configured for MIDI downloads",
		}
	}

	merged := mergeMIDIInstruments(resp.Instruments)
	midiBytes := encodeStandardMIDI(merged)

	objectKey := "clips/" + clipID + "/transcription.mid"
	if _, err := d.store.Put(ctx, objectKey, bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi"); err != nil {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusInternalServerError,
			Code:       "storage_error",
			Message:    "Failed to store MIDI transcription",
		}
	}

	instrumentsOut := make([]biz.SunoMIDIInstrument, 0, len(merged))
	notesByTrack := make([][]biz.SunoMIDINote, len(merged))
	for i, inst := range merged {
		instrumentsOut = append(instrumentsOut, biz.SunoMIDIInstrument{
			Name:      inst.Name,
			Program:   inst.Program,
			IsDrum:    inst.IsDrum,
			NoteCount: len(inst.Notes),
		})
		trackNotes := make([]biz.SunoMIDINote, len(inst.Notes))
		for j, n := range inst.Notes {
			trackNotes[j] = biz.SunoMIDINote{
				Pitch:    n.Pitch,
				Start:    n.Start,
				End:      n.End,
				Velocity: n.Velocity,
			}
		}
		notesByTrack[i] = trackNotes
	}

	notesBytes, err := json.Marshal(notesByTrack)
	if err != nil {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusInternalServerError,
			Code:       "storage_error",
			Message:    "Failed to encode MIDI notes",
		}
	}
	notesObjectKey := biz.ClipMIDINotesObjectKey(clipID)
	if _, err := d.store.Put(ctx, notesObjectKey, bytes.NewReader(notesBytes), int64(len(notesBytes)), "application/json"); err != nil {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusInternalServerError,
			Code:       "storage_error",
			Message:    "Failed to store MIDI notes",
		}
	}

	return &biz.SunoMIDITranscriptionResult{
		Status:         "ok",
		ObjectKey:      objectKey,
		NotesObjectKey: notesObjectKey,
		Instruments:    instrumentsOut,
	}, nil
}

// mergeMIDIInstruments coalesces chunked Suno MIDI instrument entries that share
// the same (name, program, is_drum) while preserving first-seen order.
func mergeMIDIInstruments(raw []studioMIDIInstrument) []studioMIDIInstrument {
	type key struct {
		name    string
		program int
		isDrum  bool
	}
	index := make(map[key]int, len(raw))
	out := make([]studioMIDIInstrument, 0, len(raw))
	for _, inst := range raw {
		k := key{
			name:    strings.TrimSpace(inst.Name),
			program: inst.Program,
			isDrum:  inst.IsDrum,
		}
		if k.name == "" {
			if k.isDrum {
				k.name = "Drums"
			} else {
				k.name = "Instrument"
			}
		}
		if idx, exists := index[k]; exists {
			out[idx].Notes = append(out[idx].Notes, inst.Notes...)
			continue
		}
		index[k] = len(out)
		notes := make([]studioMIDINote, len(inst.Notes))
		copy(notes, inst.Notes)
		out = append(out, studioMIDIInstrument{
			Name:    k.name,
			Program: k.program,
			IsDrum:  k.isDrum,
			Notes:   notes,
		})
	}
	return out
}

type midiEvent struct {
	tick   uint64
	noteOn bool
	data   []byte
}

// encodeStandardMIDI builds a Standard MIDI File (SMF Type 1) at 120 BPM
// (480 ticks/quarter = 960 ticks/sec) with one track per instrument.
func encodeStandardMIDI(instruments []studioMIDIInstrument) []byte {
	var out bytes.Buffer
	numTracks := uint16(1 + len(instruments))

	// MThd header: length=6, format=1, ntrks, division=480.
	out.WriteString("MThd")
	_ = binary.Write(&out, binary.BigEndian, uint32(6))
	_ = binary.Write(&out, binary.BigEndian, uint16(1))
	_ = binary.Write(&out, binary.BigEndian, numTracks)
	_ = binary.Write(&out, binary.BigEndian, uint16(midiTicksPerQuarter))

	// Track 0: tempo map (120 BPM = 500,000 us/quarter).
	var tempoTrack bytes.Buffer
	writeMIDIVLQ(&tempoTrack, 0)
	tempoTrack.Write([]byte{0xFF, 0x51, 0x03, 0x07, 0xA1, 0x20})
	writeMIDIVLQ(&tempoTrack, 0)
	tempoTrack.Write([]byte{0xFF, 0x2F, 0x00})
	writeMIDITrack(&out, tempoTrack.Bytes())

	nextCh := 0
	for _, inst := range instruments {
		ch := 9
		if !inst.IsDrum {
			if nextCh == 9 {
				nextCh++
			}
			ch = nextCh % 16
			if ch == 9 {
				ch = 0
			}
			nextCh++
		}

		var trk bytes.Buffer
		// Track Name meta-event.
		nameBytes := []byte(inst.Name)
		writeMIDIVLQ(&trk, 0)
		trk.Write([]byte{0xFF, 0x03})
		writeMIDIVLQ(&trk, uint64(len(nameBytes)))
		trk.Write(nameBytes)

		// Program Change for pitched instruments.
		if !inst.IsDrum {
			prog := byte(max(0, min(127, inst.Program)))
			writeMIDIVLQ(&trk, 0)
			trk.Write([]byte{0xC0 | byte(ch), prog})
		}

		events := make([]midiEvent, 0, len(inst.Notes)*2)
		for _, n := range inst.Notes {
			pitch := byte(max(0, min(127, n.Pitch)))
			vel := int(math.Round(n.Velocity * 127))
			if vel < 1 {
				vel = 1
			}
			if vel > 127 {
				vel = 127
			}
			startSec := max(0, n.Start)
			endSec := max(startSec+0.01, n.End)
			startTick := uint64(math.Round(startSec * midiTicksPerSecond))
			endTick := uint64(math.Round(endSec * midiTicksPerSecond))
			if endTick <= startTick {
				endTick = startTick + 1
			}
			events = append(events,
				midiEvent{tick: startTick, noteOn: true, data: []byte{0x90 | byte(ch), pitch, byte(vel)}},
				midiEvent{tick: endTick, noteOn: false, data: []byte{0x80 | byte(ch), pitch, 0}},
			)
		}
		sort.SliceStable(events, func(i, j int) bool {
			if events[i].tick != events[j].tick {
				return events[i].tick < events[j].tick
			}
			// Note Off before Note On at identical timestamps.
			return !events[i].noteOn && events[j].noteOn
		})

		var prevTick uint64
		for _, ev := range events {
			delta := ev.tick - prevTick
			prevTick = ev.tick
			writeMIDIVLQ(&trk, delta)
			trk.Write(ev.data)
		}

		// End of Track.
		writeMIDIVLQ(&trk, 0)
		trk.Write([]byte{0xFF, 0x2F, 0x00})
		writeMIDITrack(&out, trk.Bytes())
	}
	return out.Bytes()
}

func writeMIDITrack(dst *bytes.Buffer, payload []byte) {
	dst.WriteString("MTrk")
	_ = binary.Write(dst, binary.BigEndian, uint32(len(payload)))
	dst.Write(payload)
}

func writeMIDIVLQ(dst *bytes.Buffer, v uint64) {
	var buf [10]byte
	n := 0
	buf[n] = byte(v & 0x7F)
	n++
	v >>= 7
	for v > 0 {
		buf[n] = byte((v & 0x7F) | 0x80)
		n++
		v >>= 7
	}
	for i := n - 1; i >= 0; i-- {
		dst.WriteByte(buf[i])
	}
}

// --- MIDI Uploads (POST /v0/midi/uploads, POST /v0/midi/uploads/{id}/complete) ---

func parseMIDIExtension(filename string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case lower == "":
		return "mid", true
	case strings.HasSuffix(lower, ".midi"):
		return "midi", true
	case strings.HasSuffix(lower, ".mid"):
		return "mid", true
	default:
		return "", false
	}
}

func (d *sunoOAuthDriver) handleCreateMIDIUpload(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	if d.store == nil {
		return v0DriverError(http.StatusServiceUnavailable, "storage_unavailable", "Object storage is not configured for MIDI uploads"), nil
	}
	var req struct {
		Filename string `json:"filename"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}
	ext, ok := parseMIDIExtension(req.Filename)
	if !ok {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "filename must end with .mid or .midi"), nil
	}

	sessionID := uuid.NewString()
	objectKey := "uploads/midi/" + sessionID + "." + ext
	putURL, err := d.store.PresignPut(ctx, objectKey, sunoUploadSessionTTL)
	if err != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to create presigned MIDI upload URL"), nil
	}
	expiresAt := time.Now().UTC().Add(sunoUploadSessionTTL).Format(time.RFC3339)
	rec := sunoMIDIUploadSessionRecord{
		ID:        sessionID,
		ObjectKey: objectKey,
		Ext:       ext,
		ExpiresAt: expiresAt,
	}
	if err := d.saveDriverJSON(ctx, redisKey("suno", "midi_upload", sessionID), rec, sunoUploadSessionTTL); err != nil {
		return nil, err
	}
	return v0JSONResponse(http.StatusOK, map[string]any{
		"midi_upload_id": sessionID,
		"max_bytes":      sunoMIDIMaxBytes,
		"upload_url":     putURL,
		"expires_at":     expiresAt,
	}), nil
}

func (d *sunoOAuthDriver) handleCompleteMIDIUpload(ctx context.Context, in biz.SunoUpstreamRequest, sessionID string) (*biz.SunoUpstreamResponse, error) {
	if d.store == nil {
		return v0DriverError(http.StatusServiceUnavailable, "storage_unavailable", "Object storage is not configured for MIDI uploads"), nil
	}
	sessionID = strings.TrimSpace(sessionID)
	key := redisKey("suno", "midi_upload", sessionID)
	var rec sunoMIDIUploadSessionRecord
	ok, err := d.loadDriverJSON(ctx, key, &rec)
	if err != nil {
		return nil, err
	}
	if !ok {
		return v0DriverError(http.StatusNotFound, "not_found", "MIDI upload session not found or expired"), nil
	}

	info, err := d.store.Stat(ctx, rec.ObjectKey)
	if errors.Is(err, biz.ErrObjectNotFound) || (err == nil && info.Size == 0) {
		return v0DriverError(http.StatusConflict, "upload_not_ready", "Uploaded MIDI file has not arrived yet"), nil
	}
	if err != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to inspect uploaded MIDI file"), nil
	}

	rc, err := d.store.Open(ctx, rec.ObjectKey)
	if errors.Is(err, biz.ErrObjectNotFound) {
		return v0DriverError(http.StatusConflict, "upload_not_ready", "Uploaded MIDI file has not arrived yet"), nil
	}
	if err != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to read uploaded MIDI file"), nil
	}
	fileBytes, readErr := io.ReadAll(io.LimitReader(rc, sunoMIDIMaxBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return v0DriverError(http.StatusInternalServerError, "storage_error", "Failed to read uploaded MIDI file"), nil
	}
	cleanup := func() {
		_ = d.store.Delete(ctx, rec.ObjectKey)
		d.deleteDriverKey(ctx, key)
	}

	if len(fileBytes) == 0 {
		return v0DriverError(http.StatusConflict, "upload_not_ready", "Uploaded MIDI file is empty"), nil
	}
	if len(fileBytes) > sunoMIDIMaxBytes {
		cleanup()
		return v0DriverError(http.StatusRequestEntityTooLarge, "payload_too_large", "Uploaded MIDI file exceeds maximum allowed size"), nil
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	ext := rec.Ext
	if ext == "" {
		ext = "mid"
	}

	var upload studioAudioUpload
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/uploads/midi/", in.AccessToken, map[string]any{
		"extension": ext,
	}, &upload)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		if isPermanentMIDIUpstreamError(status) {
			cleanup()
		}
		return passthroughStudioError(status, raw), nil
	}
	if strings.TrimSpace(upload.ID) == "" || strings.TrimSpace(upload.URL) == "" || len(upload.Fields) == 0 {
		return v0DriverError(http.StatusBadGateway, "upstream_error", "Studio MIDI upload response is incomplete"), nil
	}

	if err := d.uploadAudioToS3(ctx, in.ProxyURL, &upload, "upload."+ext, fileBytes); err != nil {
		return handleS3UploadError(err)
	}

	in.AccessToken = freshAccessToken(ctx, in)
	var resp struct {
		UploadID string `json:"upload_id"`
	}
	finishPath := "/api/uploads/midi/" + url.PathEscape(strings.TrimSpace(upload.ID)) + "/upload-finish/"
	status, raw, err = d.doStudioJSON(ctx, doer, fhttp.MethodPost, finishPath, in.AccessToken, nil, &resp)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		if isPermanentMIDIUpstreamError(status) {
			cleanup()
		}
		return passthroughStudioError(status, raw), nil
	}

	id := strings.TrimSpace(resp.UploadID)
	if id == "" {
		id = strings.TrimSpace(upload.ID)
	}
	cleanup()
	return v0JSONResponse(http.StatusOK, map[string]any{
		"midi_upload_id": id,
	}), nil
}

// isPermanentMIDIUpstreamError reports whether a Studio HTTP status indicates
// a permanent client/file rejection (not an auth, rate-limit, or transient error
// that could succeed on failover).
func isPermanentMIDIUpstreamError(status int) bool {
	return status >= 400 && status < 500 &&
		status != http.StatusUnauthorized &&
		status != http.StatusForbidden &&
		status != http.StatusTooManyRequests
}
