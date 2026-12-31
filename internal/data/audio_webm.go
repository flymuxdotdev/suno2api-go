package data

import (
	"bytes"
	"errors"
	"io"
	"math/bits"

	"github.com/daniel-sullivan/go-mediatoolkit/codec"
	opuscodec "github.com/daniel-sullivan/go-mediatoolkit/codec/opus"
)

// Reading WebM.
//
// WebM is Matroska, which is EBML: nested elements, each an ID and a size
// written as variable-length integers and then a body. Browsers record
// Opus in it. Only what an audio file holds is read here: its one audio
// track, and that track's blocks.
//
// The reading is written to take anything. A recording may be cut, padded
// or corrupted anywhere; the worst that may come of that is an error. So
// nothing here starts a goroutine, allocates by a size it was told, or
// indexes without looking.

// EBML element IDs, as the first bytes of an element spell them.
const (
	idEBMLHeader  = 0x1A45DFA3
	idSegment     = 0x18538067
	idTracks      = 0x1654AE6B
	idTrackEntry  = 0xAE
	idTrackNumber = 0xD7
	idTrackType   = 0x83
	idCodecID     = 0x86
	idCodecPriv   = 0x63A2
	idAudio       = 0xE1
	idChannels    = 0x9F
	idCluster     = 0x1F43B675
	idSimpleBlock = 0xA3
	idBlockGroup  = 0xA0
	idBlock       = 0xA1
	// The masters that sit in a segment next to its clusters.
	idCues        = 0x1C53BB6B
	idTags        = 0x1254C367
	idChapters    = 0x1043A770
	idAttachments = 0x1941A469

	// maxWebMPackets caps the number of Opus packets collected from a WebM
	// file (aligned with maxMP4Samples) so a crafted laced WebM cannot
	// exhaust memory by producing millions of tiny slice headers.
	maxWebMPackets = 1 << 18
)

var errWebMTooManyPackets = errors.New("the WebM file has too many audio packets")

// webmOpus decodes the Opus track of a WebM file.
func webmOpus(b []byte) (codec.Decoder, error) {
	track, packets, err := webmAudioTrack(b)
	if err != nil {
		return nil, err
	}
	next := 0
	return opuscodec.NewDecoder(opuscodec.PacketReaderFunc(func() ([]byte, error) {
		for next < len(packets) {
			packet := packets[next]
			next++
			if len(packet) > 0 {
				return packet, nil
			}
		}
		return nil, io.EOF
	}), 48000, track.channels)
}

// webmAudioTrack finds a WebM file's audio track and lists the Opus
// packets its blocks hold, in order.
func webmAudioTrack(b []byte) (*webmTrack, [][]byte, error) {
	header, err := nextElement(b, 0)
	if err != nil || header.id != idEBMLHeader {
		return nil, nil, errors.New("the file is not WebM")
	}
	var track *webmTrack
	var packets [][]byte
	for at := header.next; at < len(b); {
		el, err := nextElement(b, at)
		if err != nil {
			break
		}
		if el.id == idSegment && track == nil {
			var serr error
			track, packets, serr = webmSegment(b, el)
			if serr != nil {
				return nil, nil, serr
			}
		}
		at = el.next
	}
	if track == nil {
		return nil, nil, errors.New("the WebM file has no audio track")
	}
	if track.codec != "A_OPUS" {
		return nil, nil, unsupportedAudio("WebM with " + track.codec)
	}
	// The OpusHead says how many channels the stream has.
	if len(track.private) >= 10 && bytes.HasPrefix(track.private, opusHead) {
		track.channels = int(track.private[9])
	}
	if track.channels < 1 || track.channels > 8 {
		return nil, nil, errors.New("the WebM file's audio track does not say how many channels it has")
	}
	return track, packets, nil
}

// webmTrack is an audio track of a WebM file.
type webmTrack struct {
	number   uint64
	codec    string
	private  []byte
	channels int
}

// webmSegment reads a segment for its audio track and that track's packets.
func webmSegment(b []byte, segment element) (*webmTrack, [][]byte, error) {
	var (
		track   *webmTrack
		packets [][]byte
	)
	for at := segment.start; at < segment.next; {
		el, err := nextElement(b, at)
		if err != nil {
			break
		}
		switch el.id {
		case idTracks:
			if track == nil {
				track = webmTracks(el.data)
			}
		case idCluster:
			// A live recording leaves its clusters open: each runs on
			// until the next element of the segment's level, which is
			// where reading the segment goes on.
			var cerr error
			at, cerr = webmCluster(b, el.start, el.next, el.open, track, &packets)
			if cerr != nil {
				return nil, nil, cerr
			}
			continue
		}
		at = el.next
	}
	return track, packets, nil
}

// webmTracks returns a Tracks element's audio track, if it has one.
func webmTracks(data []byte) *webmTrack {
	for at := 0; at < len(data); {
		el, err := nextElement(data, at)
		if err != nil {
			break
		}
		if el.id == idTrackEntry {
			if track := webmTrackEntry(el.data); track != nil {
				return track
			}
		}
		at = el.next
	}
	return nil
}

// webmTrackEntry reads a track entry. It is nil for a track that is not
// audio.
func webmTrackEntry(data []byte) *webmTrack {
	t := &webmTrack{channels: 1}
	var kind uint64
	for at := 0; at < len(data); {
		el, err := nextElement(data, at)
		if err != nil {
			break
		}
		switch el.id {
		case idTrackNumber:
			t.number = ebmlUint(el.data)
		case idTrackType:
			kind = ebmlUint(el.data)
		case idCodecID:
			t.codec = string(el.data)
		case idCodecPriv:
			t.private = el.data
		case idAudio:
			if n := int(ebmlUint(firstElement(el.data, idChannels))); n > 0 {
				t.channels = n
			}
		}
		at = el.next
	}
	if kind != 2 {
		return nil
	}
	return t
}

// firstElement returns the body of the first element of data with the ID,
// or nil if there is none.
func firstElement(data []byte, id uint64) []byte {
	for at := 0; at < len(data); {
		el, err := nextElement(data, at)
		if err != nil {
			break
		}
		if el.id == id {
			return el.data
		}
		at = el.next
	}
	return nil
}

// webmCluster reads the blocks of a cluster that starts at start, for the
// track's packets. An open cluster ends where the next element of the
// segment's level begins; a closed one at end. It says where reading the
// segment goes on.
func webmCluster(b []byte, start, end int, open bool, track *webmTrack, packets *[][]byte) (int, error) {
	at := start
	for at < end {
		el, err := nextElement(b, at)
		if err != nil {
			break
		}
		if open && isSegmentLevel(el.id) {
			break
		}
		if track != nil {
			switch el.id {
			case idSimpleBlock:
				if err := webmBlock(el.data, track.number, packets); err != nil {
					return at, err
				}
			case idBlockGroup:
				if err := webmBlockGroup(el.data, track.number, packets); err != nil {
					return at, err
				}
			}
		}
		at = el.next
	}
	return at, nil
}

func isSegmentLevel(id uint64) bool {
	switch id {
	case idCluster, idCues, idTags, idChapters, idAttachments:
		return true
	}
	return false
}

// webmBlockGroup reads a block group for its block.
func webmBlockGroup(data []byte, track uint64, packets *[][]byte) error {
	for at := 0; at < len(data); {
		el, err := nextElement(data, at)
		if err != nil {
			break
		}
		if el.id == idBlock {
			if err := webmBlock(el.data, track, packets); err != nil {
				return err
			}
		}
		at = el.next
	}
	return nil
}

// webmBlock reads a SimpleBlock or a Block: the number of the track it
// belongs to, a timecode, flags, and the frames. A block may hold more
// than one frame, laced together in one of three ways.
func webmBlock(data []byte, track uint64, packets *[][]byte) error {
	number, n, err := readVint(data, 0, false)
	if err != nil || number != track || len(data) < n+3 {
		return nil
	}
	lacing := data[n+2] >> 1 & 3
	frames := data[n+3:]
	if lacing == 0 {
		if len(frames) > 0 {
			if len(*packets) >= maxWebMPackets {
				return errWebMTooManyPackets
			}
			*packets = append(*packets, frames)
		}
		return nil
	}
	// The first byte says how many frames there are, less one.
	if len(frames) == 0 || frames[0] == 0 {
		return nil
	}
	count := int(frames[0]) + 1
	sizes := make([]int, count)
	at := 1
	switch lacing {
	case 1: // Xiph: each size is 255 for every 255 of it, then what is left.
		for i := range count - 1 {
			for {
				if at >= len(frames) {
					return nil
				}
				x := frames[at]
				at++
				sizes[i] += int(x)
				if x != 255 {
					break
				}
			}
		}
	case 2: // Fixed: every frame is as long as the others.
		for i := range sizes {
			sizes[i] = (len(frames) - 1) / count
		}
	case 3: // EBML: the first size (unsigned VINT), then signed excess-K VINT deltas.
		size, n, err := readVint(frames, at, false)
		if err != nil || size > uint64(len(frames)) {
			return nil
		}
		at += n
		sizes[0] = int(size)
		for i := 1; i < count-1; i++ {
			step, n, err := readVint(frames, at, false)
			if err != nil {
				return nil
			}
			at += n
			delta := int64(step) - (int64(1)<<(7*n-1) - 1)
			nextSize := int64(sizes[i-1]) + delta
			if nextSize < 0 || nextSize > int64(len(frames)) {
				return nil
			}
			sizes[i] = int(nextSize)
		}
	}
	start := at
	for i, size := range sizes {
		// The last frame takes all that is left.
		end := len(frames)
		if i < count-1 {
			end = start + size
		}
		if start > end || end > len(frames) {
			return nil
		}
		if end > start {
			if len(*packets) >= maxWebMPackets {
				return errWebMTooManyPackets
			}
			*packets = append(*packets, frames[start:end])
		}
		start = end
	}
	return nil
}

// element is one EBML element, read out of the bytes it was found in.
type element struct {
	id    uint64
	start int    // where its body begins
	next  int    // where the next element of its level begins
	data  []byte // its body, as far as the bytes go
	// open says its size was not given: its body runs on until the next
	// element of its level.
	open bool
}

// nextElement reads the element that starts at at.
func nextElement(b []byte, at int) (element, error) {
	id, n, err := readVint(b, at, true)
	if err != nil || n > 4 {
		return element{}, io.ErrUnexpectedEOF
	}
	size, m, err := readVint(b, at+n, false)
	if err != nil {
		return element{}, io.ErrUnexpectedEOF
	}
	el := element{id: id, start: at + n + m, next: len(b), data: b[min(at+n+m, len(b)):]}
	switch {
	case size == uint64(1)<<(7*m)-1:
		el.open = true
	default:
		// A body that would run past the bytes is what there is of it.
		if size <= uint64(len(b)-el.start) {
			if end := el.start + int(size); end >= el.start && end <= len(b) {
				el.next, el.data = end, b[el.start:end]
			}
		}
	}
	return el, nil
}

// readVint reads the variable-length integer at at. The leading zeroes of
// its first byte say how long it is, and its first one is a marker, which
// stays in the value when keepMarker is set.
func readVint(b []byte, at int, keepMarker bool) (value uint64, n int, err error) {
	if at < 0 || at >= len(b) || b[at] == 0 {
		return 0, 0, io.ErrUnexpectedEOF
	}
	n = bits.LeadingZeros8(b[at]) + 1
	if at+n > len(b) {
		return 0, 0, io.ErrUnexpectedEOF
	}
	for _, c := range b[at : at+n] {
		value = value<<8 | uint64(c)
	}
	if !keepMarker {
		value &^= 1 << (7 * n)
	}
	return value, n, nil
}

// ebmlUint reads an element's body as the unsigned integer it holds.
func ebmlUint(data []byte) uint64 {
	if len(data) > 8 {
		data = data[len(data)-8:]
	}
	var value uint64
	for _, c := range data {
		value = value<<8 | uint64(c)
	}
	return value
}
