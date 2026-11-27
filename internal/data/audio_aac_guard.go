package data

import aaccodec "github.com/daniel-sullivan/go-mediatoolkit/codec/aac"

// aacEndGuardBytes is how much ID_END padding follows every AAC access unit.
// It is larger than anything one syntactic element can read (a channel pair
// with escaped spectral data, or the longest fill or data stream element),
// so an element that runs past the end of a hostile packet still ends inside
// the padding.
const aacEndGuardBytes = 16 << 10

// aacEndGuard pads every AAC access unit with set bits before the decoder
// sees it. go-mediatoolkit's raw_data_block loop (v1.4.0,
// nativeaac.DecodeAccessUnit) only stops at ID_END and reads a ring buffer
// that wraps to the start of the packet, so a packet without a reachable
// ID_END is decoded over and over inside one Read: a 3.6 KB M4A held a CPU
// core forever, out of reach of the context and of recover. Any three bits
// read from the padding are ID_END (0b111), so the loop now ends once it
// leaves the packet. A well-formed packet ends with its own ID_END and is
// decoded exactly as before.
type aacEndGuard struct {
	pr aaccodec.PacketReader
	// buf holds the last packet followed by 0xFF up to its capacity.
	buf  []byte
	used int // bytes of buf the last packet overwrote
}

func newAACEndGuard(pr aaccodec.PacketReader) *aacEndGuard {
	return &aacEndGuard{pr: pr}
}

func (g *aacEndGuard) ReadPacket() ([]byte, error) {
	pkt, err := g.pr.ReadPacket()
	if err != nil {
		return pkt, err
	}
	size := len(pkt) + aacEndGuardBytes
	if cap(g.buf) < size {
		g.buf = make([]byte, size)
		for i := range g.buf {
			g.buf[i] = 0xFF
		}
		g.used = 0
	}
	g.buf = g.buf[:size]
	copy(g.buf, pkt)
	for i := len(pkt); i < g.used; i++ {
		g.buf[i] = 0xFF
	}
	g.used = len(pkt)
	return g.buf, nil
}
