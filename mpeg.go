package audiohash

import "bytes"

// MPEG audio frame headers (ISO 11172-3 section 2.4.2.3, ISO 13818-3
// section 2.4.2.3, and the unofficial MPEG 2.5 extension): 11 sync bits,
// then version, layer, protection, bitrate index, sample rate index,
// padding, and fields this package doesn't read.
const (
	mpegHeaderLen = 4
	syncByte      = 0xFF
	syncHigh      = 0xE0 // the 3 sync bits in the second byte

	// The version field's codes.
	mpeg25       = 0
	mpegReserved = 1
	mpeg2        = 2
	mpeg1        = 3

	// The layer field's codes, which count down: 3 is layer I.
	layerReserved = 0
	layer3        = 1
	layer2        = 2
	layer1        = 3

	bitrateFree = 0
	bitrateBad  = 15
	rateBad     = 3
	emphasisBad = 2
	modeMono    = 3
	crcLen      = 2
)

// bitrates in kbit/s by [MPEG-1 or not][layer field][index]. Index 0 is
// free format and 15 is invalid: both are refused before the lookup.
var bitrates = [2][4][15]int{
	{ // MPEG-2 and 2.5
		{},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256},
	},
	{ // MPEG-1
		{},
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384},
		{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448},
	},
}

// sampleRates in Hz by [version field][index].
var sampleRates = [4][3]int{
	mpeg25: {11025, 12000, 8000},
	mpeg2:  {22050, 24000, 16000},
	mpeg1:  {44100, 48000, 32000},
}

// A frameHeader is a valid MPEG audio frame header: every field holds a
// value the standard allows, so length is the frame's whole size.
type frameHeader struct {
	version, layer, rateIndex byte
	mono                      bool
	length                    int
}

// parseHeader reads the frame header at the start of b. Free-format
// frames, whose length the header doesn't give, are refused with the
// reserved values.
func parseHeader(b []byte) (frameHeader, bool) {
	if len(b) < mpegHeaderLen || b[0] != syncByte || b[1]&syncHigh != syncHigh {
		return frameHeader{}, false
	}
	version, layer := b[1]>>3&3, b[1]>>1&3
	bi, ri, pad := b[2]>>4, b[2]>>2&3, int(b[2]>>1&1)
	if version == mpegReserved || layer == layerReserved || bi == bitrateFree || bi == bitrateBad || ri == rateBad || b[3]&3 == emphasisBad {
		return frameHeader{}, false
	}
	v1 := 0
	if version == mpeg1 {
		v1 = 1
	}
	bitrate := bitrates[v1][layer][bi] * 1000
	rate := sampleRates[version][ri]
	var n int
	switch {
	case layer == layer1:
		n = (12*bitrate/rate + pad) * 4
	case layer == layer3 && version != mpeg1:
		n = 72*bitrate/rate + pad
	default:
		n = 144*bitrate/rate + pad
	}
	return frameHeader{version: version, layer: layer, rateIndex: ri, mono: b[3]>>6 == modeMono, length: n}, true
}

// sameStream reports whether h can follow f in one stream: the bitrate
// and channel mode may change from frame to frame, the version, layer
// and sample rate may not.
func (f frameHeader) sameStream(h frameHeader) bool {
	return f.version == h.version && f.layer == h.layer && f.rateIndex == h.rateIndex
}

// confirmFrames is how many frames in a row, each starting where the last
// ends, it takes to accept a sync found by searching rather than by
// following the frame before it. A false sync in audio data or junk
// rarely chains that far.
const confirmFrames = 3

// confirmed reports whether a stream starts at p in b: confirmFrames
// valid headers of one stream, each where the frame before it ends, the
// last of them allowed to run past b's end. A chain that ends exactly at
// b's end counts with fewer.
func confirmed(b []byte, p int) bool {
	first, ok := parseHeader(b[p:])
	if !ok {
		return false
	}
	q := p
	for range confirmFrames - 1 {
		h, ok := parseHeader(b[q:])
		if !ok || !h.sameStream(first) {
			return false
		}
		q += h.length
		if q >= len(b) {
			return q == len(b)
		}
	}
	h, ok := parseHeader(b[q:])
	return ok && h.sameStream(first)
}

// findSync is the first offset at or after p where a confirmed stream
// starts, or -1.
func findSync(b []byte, p int) int {
	for p+mpegHeaderLen <= len(b) {
		i := bytes.IndexByte(b[p:len(b)-mpegHeaderLen+1], syncByte)
		if i < 0 {
			return -1
		}
		if confirmed(b, p+i) {
			return p + i
		}
		p += i + 1
	}
	return -1
}

// vbriAt is where a Fraunhofer VBRI tag sits in its frame, whatever the
// version and channel mode.
const vbriAt = mpegHeaderLen + 32

// sideInfoLen is the length of a layer III frame's side information,
// which a Xing or Info tag follows.
func (f frameHeader) sideInfoLen() int {
	switch {
	case f.version == mpeg1 && f.mono:
		return 17
	case f.version == mpeg1:
		return 32
	case f.mono:
		return 9
	}
	return 17
}

// isInfoFrame reports whether frame, a whole layer III frame, is an
// encoder's info frame rather than audio: a Xing or Info tag (LAME and
// most encoders) after the side information, or a VBRI tag. Such a frame
// holds no audio, players skip it, and tools rewrite it: VBR header
// repair adds or rebuilds it, gain tools fill in its ReplayGain fields.
func isInfoFrame(frame []byte, h frameHeader) bool {
	if h.layer != layer3 {
		return false
	}
	at := mpegHeaderLen + h.sideInfoLen()
	// Writers disagree on whether a CRC shifts the tag; look in both places.
	for _, o := range []int{at, at + crcLen} {
		if o+4 <= len(frame) {
			if tag := string(frame[o : o+4]); tag == "Xing" || tag == "Info" {
				return true
			}
		}
	}
	return vbriAt+4 <= len(frame) && string(frame[vbriAt:vbriAt+4]) == "VBRI"
}

// walkFrames finds the MPEG audio frames in seg, a stretch of a file free
// of tags that starts at base, and returns their ranges in the file, and
// those of the info frames it left out. It leaves out an encoder's info
// frame wherever a frame sits, since two files joined end to end hold one
// in the middle; bytes before the first frame (Gap); bytes that aren't
// frames after one (Junk); and a last frame that runs past seg's end
// (Truncated).
func walkFrames(seg []byte, base int64) (ranges, info []Range, flags Flags) {
	at := func(from, to int) Range { return Range{base + int64(from), base + int64(to)} }
	add := func(from, to int) {
		r := at(from, to)
		if n := len(ranges); n > 0 && ranges[n-1].End == r.Start {
			ranges[n-1].End = r.End
			return
		}
		ranges = append(ranges, r)
	}
	skip := func(walked bool) {
		if walked {
			flags |= Junk
		} else {
			flags |= Gap
		}
	}
	// walked: a frame was found in seg. synced: p is where the last frame
	// ended, and stream is that frame's header.
	p, walked, synced := 0, false, false
	var stream frameHeader
	for p < len(seg) {
		if synced {
			h, ok := parseHeader(seg[p:])
			if ok && h.sameStream(stream) {
				if p+h.length > len(seg) {
					return ranges, info, flags | Truncated
				}
				if isInfoFrame(seg[p:p+h.length], h) {
					info = append(info, at(p, p+h.length))
				} else {
					add(p, p+h.length)
				}
				p, walked = p+h.length, true
				continue
			}
		}
		q := findSync(seg, p)
		if q < 0 {
			skip(walked)
			return ranges, info, flags
		}
		if q > p {
			skip(walked)
		}
		stream, _ = parseHeader(seg[q:])
		p, synced = q, true
	}
	return ranges, info, flags
}
