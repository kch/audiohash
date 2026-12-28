// Package audiohash hashes the audio in a music file and nothing else:
// copies of a file that differ only in their tags (retagged, a new cover,
// different padding, tags added at the end or in the middle) hash the
// same. It reads MP3 (MPEG audio, layers I to III), MP4 (m4a and
// relatives), FLAC, WAV and AIFF.
//
// The audio bytes are the bytes left once every tag is taken out: for
// MP3 the MPEG frames between the tags, without an encoder's info frame
// (Xing, Info or VBRI) wherever one sits and without bytes that aren't
// frames; for MP4 the payload of each mdat box; for FLAC everything after
// the metadata blocks but tags, up to the end of the last whole frame;
// for WAV the data chunk's payload, for AIFF the SSND chunk's sample
// data, up to the tags at the end. Two files with the same audio bytes
// have the same hash; a re-encode does not, since its bytes differ. A
// file with no audio bytes has no hash (ErrNoAudio).
//
// The package only reads. Its functions never print, exit or read stdin.
package audiohash

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"

	"github.com/zeebo/xxh3"
)

// Algorithm is the hash function a Digest comes from. The zero value is
// XXH128.
type Algorithm int

const (
	// XXH128 is XXH3's 128-bit hash, as xxh128sum computes it: fast, and
	// at 128 bits accidental collisions don't happen at any library size.
	XXH128 Algorithm = iota
	// SHA256 is SHA-256, as shasum -a 256 computes it, for when a
	// cryptographic hash is wanted.
	SHA256
)

// String is the algorithm's name, as it prefixes a Digest: "xxh128" or
// "sha256".
func (a Algorithm) String() string {
	switch a {
	case XXH128:
		return "xxh128"
	case SHA256:
		return "sha256"
	}
	return fmt.Sprintf("Algorithm(%d)", int(a))
}

// Size is the length of the algorithm's digest in bytes.
func (a Algorithm) Size() int {
	if a == SHA256 {
		return sha256.Size
	}
	return 16
}

// ParseAlgorithm is the algorithm a name gives, the name String returns.
func ParseAlgorithm(name string) (Algorithm, error) {
	for _, a := range []Algorithm{XXH128, SHA256} {
		if name == a.String() {
			return a, nil
		}
	}
	return 0, fmt.Errorf("unknown hash algorithm %q (xxh128 or sha256)", name)
}

// streamHash is a hash.Hash computing a's digest.
func (a Algorithm) streamHash() (hash.Hash, error) {
	switch a {
	case XXH128:
		return xxh3.New128(), nil
	case SHA256:
		return sha256.New(), nil
	}
	return nil, fmt.Errorf("unknown hash algorithm %v", a)
}

// A Digest is a hash and the algorithm it comes from. Digests compare
// equal with == only when both match, so they can key a map.
type Digest struct {
	alg Algorithm
	sum [sha256.Size]byte
}

// Algorithm is the algorithm the digest comes from.
func (d Digest) Algorithm() Algorithm { return d.alg }

// Bytes is the digest in canonical form: big-endian for XXH128, the
// order xxh128sum prints it in.
func (d Digest) Bytes() []byte { return bytes.Clone(d.sum[:d.alg.Size()]) }

// Hex is the digest in lowercase hex, exactly as xxh128sum or
// shasum -a 256 print it for the same bytes.
func (d Digest) Hex() string { return hex.EncodeToString(d.sum[:d.alg.Size()]) }

// String is the digest with its algorithm as a prefix, as in
// "xxh128:<hex>", so digests from different algorithms can't be mixed up.
func (d Digest) String() string { return d.alg.String() + ":" + d.Hex() }

// Format is the kind of file the audio came from.
type Format int

const (
	MP3 Format = iota + 1 // MPEG audio, layers I to III
	MP4                   // MP4 and its relatives: m4a, m4b, m4p, mp4
	FLAC
	WAV
	AIFF // AIFF and AIFF-C
)

// String is the format's name.
func (f Format) String() string {
	switch f {
	case MP3:
		return "mp3"
	case MP4:
		return "mp4"
	case FLAC:
		return "flac"
	case WAV:
		return "wav"
	case AIFF:
		return "aiff"
	}
	return fmt.Sprintf("Format(%d)", int(f))
}

// Flags note what finding the audio met that is worth knowing about.
// None of them change what a hash means.
type Flags uint8

const (
	// Joined: a tag, or an MPEG info frame, sits in the middle of the
	// audio, with audio before and after it, as in files joined end to
	// end. It is left out like any other.
	Joined Flags = 1 << iota
	// Gap: bytes before the first MPEG frame after a tag, or at the start
	// of the file, were left out: zeros or junk a tagger left.
	Gap
	// Junk: bytes after an MPEG frame that aren't frames or tags, between
	// frames or after the last one, bytes after a FLAC file's last whole
	// frame, or an MP4 file's bytes past a broken box after its audio,
	// were left out.
	Junk
	// Truncated: the last MPEG or FLAC frame, or the audio chunk or box,
	// runs past the end of the file, or into a tag. What is there of a
	// frame is left out; what is there of a chunk or box is hashed.
	Truncated
)

// flagNames gives each flag's name, in the order String lists them.
var flagNames = []struct {
	flag Flags
	name string
}{{Joined, "joined"}, {Gap, "gap"}, {Junk, "junk"}, {Truncated, "truncated"}}

// Has reports whether every flag in g is set in f.
func (f Flags) Has(g Flags) bool { return f&g == g }

// String lists the flags set, comma-separated, or "-" for none.
func (f Flags) String() string {
	var names []string
	for _, n := range flagNames {
		if f.Has(n.flag) {
			names = append(names, n.name)
		}
	}
	if len(names) == 0 {
		return "-"
	}
	return strings.Join(names, ",")
}

// A Range is the bytes from Start up to End, not including it, in a file.
type Range struct{ Start, End int64 }

// Len is the number of bytes in the range.
func (r Range) Len() int64 { return r.End - r.Start }

// Result is the hash of one file's audio and how it was found.
type Result struct {
	Digest Digest
	Format Format
	// Size is the number of audio bytes hashed, the sum of the ranges.
	Size int64
	// Ranges are the audio bytes hashed, in file order, none empty and no
	// two touching: hashing them in order gives Digest.
	Ranges []Range
	Flags  Flags
}

// ErrUnknownFormat is returned for a file that is none of the formats
// read: no MPEG frames, no MP4, FLAC, WAV or AIFF structure, or a
// container known to hold something else (Ogg, Matroska, AVI, ASF, Wave64)
// even when MPEG frames sit inside it.
var ErrUnknownFormat = errors.New("unknown audio format")

// ErrNoAudio is returned for a file in a format read that holds no audio
// once its tags are left out: an empty file, a file of tags alone, an MP4
// file with no mdat box, a WAV or AIFF file with no sample data, a FLAC
// file of metadata alone. Such files have no hash: a hash of nothing would
// make them all equal.
var ErrNoAudio = errors.New("no audio")

// ErrDamaged is returned for a file whose structure breaks before any of
// its audio is found, such as an MP4 box with an impossible size before
// the first mdat box: the audio past it can't be found, and a hash of
// what comes before it would stand for the whole file.
var ErrDamaged = errors.New("damaged file structure")

// ErrInternal is returned by File when finding or hashing the audio
// failed in a way that is a fault of this package, not of the file.
var ErrInternal = errors.New("internal error")

// Bytes hashes the audio in b, a whole file, with alg. A file with no
// audio gives ErrNoAudio, one in no format read ErrUnknownFormat.
func Bytes(b []byte, alg Algorithm) (Result, error) {
	h, err := alg.streamHash()
	if err != nil {
		return Result{}, err
	}
	l, err := layoutOf(b)
	if err != nil {
		return Result{}, err
	}
	res := Result{Format: l.format, Ranges: l.ranges, Flags: l.flags}
	for _, r := range l.ranges {
		h.Write(b[r.Start:r.End])
		res.Size += r.Len()
	}
	if res.Size == 0 {
		return Result{}, ErrNoAudio
	}
	res.Digest.alg = alg
	copy(res.Digest.sum[:], h.Sum(nil))
	return res, nil
}

// Sum hashes the audio in the size bytes r holds, with alg. It reads them
// all into memory; File maps a file instead.
func Sum(r io.ReaderAt, size int64, alg Algorithm) (Result, error) {
	if size < 0 {
		return Result{}, fmt.Errorf("audiohash: negative size %d", size)
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(r, 0, size), b); err != nil {
		return Result{}, err
	}
	return Bytes(b, alg)
}
