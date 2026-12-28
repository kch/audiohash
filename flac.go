package audiohash

import "bytes"

// FLAC frames (RFC 9639 section 9) have no length in their header: a
// frame ends where its CRC-16 does, and finding that takes a CRC over the
// frame. Hashing a FLAC file walks no frames. It hashes everything after
// the metadata, but tags, and leaves out the bytes after the last whole
// frame, where tag leftovers sit (a second ID3v1 tag, an APE footer the
// region finder couldn't place). Only the stream's last frames are read
// for that, and bytes in the middle of the stream are hashed as they are.

// flacTail bounds how far before a stretch's end its last frame is looked
// for, and flacTries how many frame headers there are tried, so a damaged
// or hostile file costs a bounded CRC. A FLAC frame is rarely over a
// megabyte.
const (
	flacTail  = 16 << 20
	flacTries = 8
)

// A FLAC frame header's fixed fields (RFC 9639 section 9.1): the 15-bit
// sync code and the blocking strategy bit, the block size and sample rate
// codes, the channel assignment, sample size and a reserved bit. Then the
// frame or sample number, coded like UTF-8 in 1 to 7 bytes, an 8 or 16 bit
// block size or sample rate when their codes say so, and a CRC-8.
const (
	flacSync         = 0xF8 // with 0xFF before it; the low bit is the blocking strategy
	flacBlockBad     = 0
	flacBlock8       = 6
	flacBlock16      = 7
	flacRateBad      = 15
	flacRate8        = 12
	flacRate16       = 13
	flacRate16Tens   = 14
	flacChannelsMax  = 10
	flacSampleBad    = 3
	flacMinFrame     = 6 + 1 + 2 // the shortest header, a subframe byte, the CRC-16
	flacHeaderFixed  = 4
	flacNumberMaxLen = 7
)

// flacHeaderAt reports whether a valid FLAC frame header, its CRC-8
// matching, starts b.
func flacHeaderAt(b []byte) bool {
	if len(b) < flacHeaderFixed+2 || b[0] != 0xFF || b[1]&0xFE != flacSync {
		return false
	}
	block, rate := b[2]>>4, b[2]&0xF
	channels, sample, reserved := b[3]>>4, b[3]>>1&7, b[3]&1
	if block == flacBlockBad || rate == flacRateBad || channels > flacChannelsMax || sample == flacSampleBad || reserved != 0 {
		return false
	}
	n := flacHeaderFixed
	extra := 0
	switch c := b[n]; {
	case c&0x80 == 0:
	case c&0xE0 == 0xC0:
		extra = 1
	case c&0xF0 == 0xE0:
		extra = 2
	case c&0xF8 == 0xF0:
		extra = 3
	case c&0xFC == 0xF8:
		extra = 4
	case c&0xFE == 0xFC:
		extra = 5
	case c == 0xFE:
		extra = 6
	default:
		return false
	}
	if n+1+extra > len(b) {
		return false
	}
	for _, c := range b[n+1 : n+1+extra] {
		if c&0xC0 != 0x80 {
			return false
		}
	}
	n += 1 + extra
	switch block {
	case flacBlock8:
		n++
	case flacBlock16:
		n += 2
	}
	switch rate {
	case flacRate8:
		n++
	case flacRate16, flacRate16Tens:
		n += 2
	}
	return n < len(b) && crc8(b[:n]) == b[n]
}

// flacEnd is where the last whole FLAC frame in seg ends, and the flag
// for what follows it: Junk, or Truncated when a frame starts there and
// never ends. Trying the frame headers nearest the end first, it takes
// the first whose CRC-16 closes: the CRC of a whole frame, its own CRC
// included, is 0, and stays 0 over each whole frame after it, so the
// frames end where it last turns 0. With no frame found, seg is kept
// whole.
func flacEnd(seg []byte) (int, Flags) {
	lo := max(0, len(seg)-flacTail)
	p := len(seg)
	for tries := 0; tries < flacTries; {
		i := bytes.LastIndexByte(seg[lo:p], 0xFF)
		if i < 0 {
			break
		}
		p = lo + i
		if !flacHeaderAt(seg[p:]) {
			continue
		}
		tries++
		q := lastClose(seg, p)
		switch {
		case q < 0:
			continue
		case q == len(seg):
			return q, 0
		case flacHeaderAt(seg[q:]):
			return q, Truncated
		}
		return q, Junk
	}
	return len(seg), 0
}

// lastClose is where the CRC-16 over seg from p last turns 0, or -1 when
// it never does past the shortest frame. Zero bytes keep it at 0, so it is
// where the last run of zero states starts, plus one zero byte: a frame
// whose CRC ends in 0x00 turns the CRC to 0 one byte early, which reads
// the same as a frame followed by a zero byte. Taking the byte keeps a
// frame whole, and a file whose frames end it hashes to its end.
func lastClose(seg []byte, p int) int {
	var crc uint16
	last, run := -1, -1
	for k := p; k < len(seg); k++ {
		crc = crc<<8 ^ crc16Table[byte(crc>>8)^seg[k]]
		switch {
		case crc != 0:
			run = -1
		case run < 0 && k+1-p >= flacMinFrame:
			run = k + 1
			last = run
		}
	}
	if last >= 0 && last < len(seg) && seg[last] == 0 {
		last++
	}
	return last
}

// crc8 is FLAC's header CRC: polynomial x^8 + x^2 + x + 1, from 0.
func crc8(b []byte) byte {
	var c byte
	for _, x := range b {
		c = crc8Table[c^x]
	}
	return c
}

// The CRC tables, most significant bit first: CRC-8 with polynomial 0x07
// and CRC-16 with polynomial 0x8005, as FLAC uses them.
var (
	crc8Table  [256]byte
	crc16Table [256]uint16
)

func init() {
	for i := range 256 {
		c8, c16 := byte(i), uint16(i)<<8
		for range 8 {
			c8 = c8<<1 ^ byte(0x07*int(c8>>7))
			c16 = c16<<1 ^ uint16(0x8005*int(c16>>15))
		}
		crc8Table[i], crc16Table[i] = c8, c16
	}
}
