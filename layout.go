package audiohash

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/kch/7A65/regions"
)

// A layout is where a file's audio is: its format, the audio's ranges,
// and the flags finding them raised.
type layout struct {
	format Format
	ranges []Range
	flags  Flags
}

// layoutOf finds the audio in b, a whole file. The tag regions come
// first; the bytes after the tags at the start say which format the
// file is, and that format's structure gives the audio.
func layoutOf(b []byte) (layout, error) {
	size := int64(len(b))
	rd := bytes.NewReader(b)
	tags, _, err := regions.FindWith(rd, size, true)
	if err != nil {
		return layout{}, err
	}
	start := afterLeading(tags)
	if i := slices.IndexFunc(tags, func(r regions.Region) bool { return r.Kind == regions.FLAC }); i >= 0 {
		return tagged(rd, b, tags, tags[i].End(), FLAC)
	}
	at := func(off int64, s string) bool {
		return off >= 0 && off+int64(len(s)) <= size && string(b[off:off+int64(len(s))]) == s
	}
	tail := tailStart(tags, start, size)
	switch {
	case at(start+4, "ftyp"):
		return mp4Layout(b, start, tail)
	case at(start, "RIFF") && at(start+8, "WAVE"):
		return chunkLayout(b, start, tail, WAV, false), nil
	case (at(start, "RF64") || at(start, "BW64")) && at(start+8, "WAVE"):
		return chunkLayout(b, start, tail, WAV, true), nil
	case at(start, "FORM") && (at(start+8, "AIFF") || at(start+8, "AIFC")):
		return chunkLayout(b, start, tail, AIFF, false), nil
	case slices.ContainsFunc(foreign, func(m string) bool { return at(start, m) }):
		return layout{}, ErrUnknownFormat
	}
	return tagged(rd, b, tags, 0, MP3)
}

// foreign is the magic of containers that hold something other than the
// formats read, or that hold one in a way this package doesn't walk:
// RIFF and FORM files of other types (AVI among them) and RF64 or BW64
// files that aren't WAVE, Sony Wave64, Ogg, Matroska and WebM (EBML),
// ASF (WMA and WMV). Video files with an MP3 sound track hold chains of
// valid MPEG headers; walked as MP3 they would hash their video too.
var foreign = []string{
	"RIFF", "RF64", "BW64", "FORM",
	"riff\x2e\x91\xcf\x11\xa5\xd6\x28\xdb\x04\xc1\x00\x00",
	"OggS",
	"\x1a\x45\xdf\xa3",
	"\x30\x26\xb2\x75\x8e\x66\xcf\x11\xa6\xd9\x00\xaa\x00\x62\xce\x6c",
}

// afterLeading is where the tags at the start of a file end: the end of
// the region at offset 0 and of each region that starts where the one
// before it ends.
func afterLeading(tags []regions.Region) int64 {
	var off int64
	for _, r := range tags {
		if r.Offset == off {
			off = r.End()
		}
	}
	return off
}

// tailStart is where the tags at the end of a file begin: the first
// region past start, or size when there is none.
func tailStart(tags []regions.Region, start, size int64) int64 {
	for _, r := range tags {
		if r.Offset >= start && r.Kind != regions.MP4 {
			return r.Offset
		}
	}
	return size
}

// tagged is the layout of a format whose audio is whatever lies between
// its tags, from 'from' on: MP3, kept to its MPEG frames, and FLAC, kept
// to where its last whole frame ends. Tags in the middle are looked for
// too: joined files have them.
func tagged(rd *bytes.Reader, b []byte, tags []regions.Region, from int64, f Format) (layout, error) {
	mid, err := regions.MidTags(rd, int64(len(b)), tags)
	if err != nil {
		return layout{}, err
	}
	l := layout{format: f}
	gaps := between(append(slices.Clone(tags), mid...), from, int64(len(b)))
	// The spans in the middle of the audio that mark a join: tags, and
	// for MP3 the info frames.
	var joins []Range
	for _, r := range mid {
		joins = append(joins, Range{r.Offset, r.End()})
	}
	var left int64
	for _, g := range gaps {
		if f == FLAC {
			end, flags := flacEnd(b[g.Start:g.End])
			l.ranges = append(l.ranges, Range{g.Start, g.Start + int64(end)})
			l.flags |= flags
			continue
		}
		rs, info, flags := walkFrames(b[g.Start:g.End], g.Start)
		l.ranges = append(l.ranges, rs...)
		joins = append(joins, info...)
		l.flags |= flags
		left += g.Len()
	}
	// Bytes outside any tag but no frames in them: not MPEG audio.
	if len(l.ranges) == 0 && left > 0 {
		return layout{}, ErrUnknownFormat
	}
	if slices.ContainsFunc(joins, func(j Range) bool { return splits(l.ranges, j) }) {
		l.flags |= Joined
	}
	l.ranges = merged(l.ranges)
	return l, nil
}

// splits reports whether audio comes both before and after j: a tag or
// an info frame there is in the middle of the audio, not at its start or
// end.
func splits(audio []Range, j Range) bool {
	before := slices.ContainsFunc(audio, func(r Range) bool { return r.End <= j.Start })
	after := slices.ContainsFunc(audio, func(r Range) bool { return r.Start >= j.End })
	return before && after
}

// between is the stretches from 'from' to size that no region covers.
func between(tags []regions.Region, from, size int64) []Range {
	slices.SortFunc(tags, func(a, b regions.Region) int { return cmp.Compare(a.Offset, b.Offset) })
	var out []Range
	p := from
	for _, r := range tags {
		if r.Offset > p {
			out = append(out, Range{p, min(r.Offset, size)})
		}
		p = max(p, r.End())
	}
	if p < size {
		out = append(out, Range{p, size})
	}
	return out
}

// merged joins ranges that touch. The ranges are in order and don't
// overlap.
func merged(rs []Range) []Range {
	var out []Range
	for _, r := range rs {
		if n := len(out); n > 0 && out[n-1].End == r.Start {
			out[n-1].End = r.End
			continue
		}
		out = append(out, r)
	}
	return out
}

// MP4 box headers (ISO 14496-12 section 4.2): a 32-bit size and a type,
// then a 64-bit size when the 32-bit one is 1. A size of 0 runs to the
// end of the file.
const (
	boxHeader      = 8
	largeBoxHeader = 16
	sizeIsLarge    = 1
	sizeToEnd      = 0
)

// mp4Layout is the payload of every top-level mdat box, the audio data,
// walking the boxes from start to end, where the tags at the end start.
// The rest of an MP4 file is boxes describing it, the tags among them,
// and the sample tables, whose chunk offsets move when the tags grow. A
// box whose size can't be right ends the walk, since where the next box
// starts is then unknown: past an mdat box it is junk, before any it is
// ErrDamaged.
func mp4Layout(b []byte, start, end int64) (layout, error) {
	l := layout{format: MP4}
	size := int64(len(b))
	mdats := 0
	broken := func(kind string, off int64) (layout, error) {
		if mdats == 0 {
			return layout{}, fmt.Errorf("%w: MP4 box %q at %d has a broken size, before any mdat box", ErrDamaged, kind, off)
		}
		return l.with(Junk), nil
	}
	for off := start; off+boxHeader <= end; {
		n, header := int64(binary.BigEndian.Uint32(b[off:])), int64(boxHeader)
		kind := string(b[off+4 : off+8])
		switch n {
		case sizeIsLarge:
			if off+largeBoxHeader > size {
				return broken(kind, off)
			}
			big := binary.BigEndian.Uint64(b[off+boxHeader:])
			n, header = int64(min(big, uint64(size))), largeBoxHeader
		case sizeToEnd:
			n = end - off
		}
		if n < header {
			return broken(kind, off)
		}
		if off+n > end {
			if kind != "mdat" {
				return broken(kind, off)
			}
			l = l.with(Truncated)
			n = end - off
		}
		if kind == "mdat" {
			mdats++
			if n > header {
				l.ranges = append(l.ranges, Range{off + header, off + n})
			}
		}
		off += n
	}
	l.ranges = merged(l.ranges)
	return l, nil
}

// with is l with flags added.
func (l layout) with(f Flags) layout {
	l.flags |= f
	return l
}

// chunkLayout is the sample data of a RIFF WAVE file's data chunk or an
// AIFF file's SSND chunk, the first one, walking the chunks from start.
// WAVE sizes are little-endian, AIFF's big-endian; chunks are padded to
// an even length. An SSND chunk's data starts after an offset and a block
// size, and the offset more. In an RF64 or BW64 file (EBU Tech 3306) a
// data chunk size of 0xFFFFFFFF stands for the 64-bit size in the ds64
// chunk before it. The sample data stops at tail, where the tags at the
// end of the file start: a chunk that runs past it is cut there.
func chunkLayout(b []byte, start, tail int64, f Format, rf64 bool) layout {
	l := layout{format: f}
	size := int64(len(b))
	u32 := binary.BigEndian.Uint32
	want := "SSND"
	if f == WAV {
		u32, want = binary.LittleEndian.Uint32, "data"
	}
	const formHeader, chunkHeader = 12, 8
	// ds64 holds the RIFF size, then the data size, 64 bits each.
	const ds64Data, ds64Min = 8, 16
	dataSize := int64(-1)
	for off := start + formHeader; off+chunkHeader <= size; {
		n := int64(u32(b[off+4:]))
		data := off + chunkHeader
		id := string(b[off : off+4])
		if rf64 && id == "ds64" && n >= ds64Min && data+ds64Min <= size {
			dataSize = int64(min(binary.LittleEndian.Uint64(b[data+ds64Data:]), uint64(size)))
		}
		if id != want {
			off = data + n + n&1
			continue
		}
		if rf64 && n == 0xFFFFFFFF && dataSize >= 0 {
			n = dataSize
		}
		end := data + n
		if end > tail {
			end = tail
			l.flags |= Truncated
		}
		if f == AIFF {
			const ssndHeader = 8
			if data+ssndHeader > end {
				return l
			}
			data += ssndHeader + int64(u32(b[data:]))
		}
		if data < end {
			l.ranges = []Range{{data, end}}
		}
		return l
	}
	return l
}
