package audiohash_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kch/audiohash"
)

// Fixtures are synthetic: random bytes for audio data, made-up text.

// frameLen is the length of an MPEG-1 layer III frame at 128 kbit/s and
// 44.1 kHz with no padding: 144 * 128000 / 44100.
const frameLen = 417

// frameHead is that frame's header.
var frameHead = []byte{0xFF, 0xFB, 0x90, 0x00}

// frames is n MPEG frames with random data from seed.
func frames(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, seed))
	var b []byte
	for range n {
		f := make([]byte, frameLen)
		copy(f, frameHead)
		for i := 4; i < frameLen; i++ {
			f[i] = byte(r.Uint32())
		}
		b = append(b, f...)
	}
	return b
}

// infoFrame is a LAME info frame: an MPEG frame holding an Info tag after
// its side information, with fill as the rest of the tag (gain fields,
// encoder version and so on).
func infoFrame(fill byte) []byte {
	f := make([]byte, frameLen)
	copy(f, frameHead)
	copy(f[4+32:], "Info")
	for i := 4 + 32 + 4; i < 200; i++ {
		f[i] = fill
	}
	return f
}

func ss(n int) []byte {
	return []byte{byte(n >> 21 & 0x7F), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}
}

func frame23(id, text string) []byte {
	body := append([]byte{0}, text...)
	b := append([]byte(id), 0, 0, 0, 0, 0, 0)
	binary.BigEndian.PutUint32(b[4:8], uint32(len(body)))
	return append(b, body...)
}

func frame24(id, text string) []byte {
	body := append([]byte{3}, text...)
	return append(append(append([]byte(id), ss(len(body))...), 0, 0), body...)
}

func v23Tag(frames ...[]byte) []byte {
	body := bytes.Join(frames, nil)
	body = append(body, make([]byte, 16)...) // padding
	return append(append([]byte("ID3\x03\x00\x00"), ss(len(body))...), body...)
}

// v24Tag is an ID3v2.4 tag at the start with padding bytes of padding.
func v24Tag(padding int, frames ...[]byte) []byte {
	body := append(bytes.Join(frames, nil), make([]byte, padding)...)
	return append(append([]byte("ID3\x04\x00\x00"), ss(len(body))...), body...)
}

// v24Appended is an ID3v2.4 tag with a footer, as appended at a file's end.
func v24Appended(frames ...[]byte) []byte {
	body := bytes.Join(frames, nil)
	h := append([]byte("ID3\x04\x00\x10"), ss(len(body))...)
	f := append([]byte("3DI\x04\x00\x10"), ss(len(body))...)
	return append(append(h, body...), f...)
}

func v1(title string) []byte {
	b := make([]byte, 128)
	copy(b, "TAG")
	copy(b[3:], title)
	b[127] = 17
	return b
}

// apeTag is an APEv2 tag with a header and a footer.
func apeTag(key, value string) []byte {
	item := binary.LittleEndian.AppendUint32(nil, uint32(len(value)))
	item = append(append(append(item, 0, 0, 0, 0), key...), 0)
	item = append(item, value...)
	block := func(header bool) []byte {
		b := make([]byte, 32)
		copy(b, "APETAGEX")
		binary.LittleEndian.PutUint32(b[8:], 2000)
		binary.LittleEndian.PutUint32(b[12:], uint32(len(item)+32))
		binary.LittleEndian.PutUint32(b[16:], 1)
		flags := uint32(1 << 31)
		if header {
			flags |= 1 << 29
		}
		binary.LittleEndian.PutUint32(b[20:], flags)
		return b
	}
	return bytes.Join([][]byte{block(true), item, block(false)}, nil)
}

func lyrics3v2(title string) []byte {
	body := "LYRICSBEGIN" + "IND00002" + "10" + fmt.Sprintf("ETT%05d%s", len(title), title)
	return []byte(body + fmt.Sprintf("%06d", len(body)) + "LYRICS200")
}

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func hash(t *testing.T, file []byte) audiohash.Result {
	t.Helper()
	r, err := audiohash.Bytes(file, audiohash.XXH128)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The same MPEG audio hashes the same under any tags, wherever they sit,
// with an info frame or a different one, and with zeros or junk around
// the frames; the flags say what was left out.
func TestMP3TagsIgnored(t *testing.T) {
	audio := frames(1, 60)
	first, rest := audio[:20*frameLen], audio[20*frameLen:]
	title := frame23("TIT2", "A Title")
	want := hash(t, audio)
	if want.Size != int64(len(audio)) || want.Flags != 0 || want.Format != audiohash.MP3 {
		t.Fatalf("plain audio: %+v", want)
	}
	cases := []struct {
		name  string
		file  []byte
		flags audiohash.Flags
	}{
		{"ID3v2.3", join(v23Tag(title, frame23("TPE1", "Someone")), audio), 0},
		{"ID3v2.4 with padding", join(v24Tag(4000, frame24("TIT2", "Another")), audio), 0},
		{"ID3v1", join(audio, v1("V1 Title")), 0},
		{"APE", join(audio, apeTag("Title", "APE Title")), 0},
		{"Lyrics3 and ID3v1", join(audio, lyrics3v2("Lyrics Title"), v1("V1")), 0},
		{"appended ID3v2.4", join(audio, v24Appended(frame24("TIT2", "End"))), 0},
		{"every kind", join(v23Tag(title), audio, apeTag("Title", "x"), lyrics3v2("y"), v24Appended(frame24("TIT2", "z")), v1("w")), 0},
		{"mid-file tag", join(v23Tag(title), first, v23Tag(frame23("TIT2", "Second Part")), rest), audiohash.Joined},
		{"gap zeros", join(v23Tag(title), make([]byte, 700), audio), audiohash.Gap},
		{"junk at the start", join([]byte("junk junk"), audio), audiohash.Gap},
		{"zeros before ID3v1", join(audio, make([]byte, 300), v1("T")), audiohash.Junk},
		{"junk between frames", join(first, []byte("\x00\x00JUNK"), rest), audiohash.Junk},
		{"info frame", join(v23Tag(title), infoFrame(1), audio), 0},
		{"another info frame", join(infoFrame(2), audio), 0},
		{"cut last frame", join(audio, frameHead, make([]byte, 100), v1("T")), audiohash.Truncated},
	}
	for _, c := range cases {
		got := hash(t, c.file)
		if got.Digest != want.Digest || got.Size != want.Size {
			t.Errorf("%s: %v %d, want %v %d (ranges %v)", c.name, got.Digest, got.Size, want.Digest, want.Size, got.Ranges)
		}
		if got.Flags != c.flags {
			t.Errorf("%s: flags %v, want %v", c.name, got.Flags, c.flags)
		}
	}
}

// Different audio hashes differently: one byte changed, a frame missing,
// a frame added.
func TestMP3AudioCounts(t *testing.T) {
	audio := frames(1, 60)
	want := hash(t, audio)
	changed := bytes.Clone(audio)
	changed[30*frameLen+100] ^= 1
	for name, file := range map[string][]byte{
		"one byte":     changed,
		"a frame less": audio[:59*frameLen],
		"a frame more": join(audio, frames(2, 1)),
		"other audio":  frames(3, 60),
	} {
		if got := hash(t, file); got.Digest == want.Digest {
			t.Errorf("%s: same digest", name)
		}
	}
}

// A run of bytes that only looks like one frame header, in junk before
// the audio, isn't taken for the audio's start.
func TestFalseSyncSkipped(t *testing.T) {
	audio := frames(1, 30)
	junk := append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 50)...)
	got := hash(t, join(v23Tag(frame23("TIT2", "T")), junk, audio))
	if want := hash(t, audio); got.Digest != want.Digest || !got.Flags.Has(audiohash.Gap) {
		t.Errorf("got %+v, want %v", got, want.Digest)
	}
}

func box(kind string, body ...[]byte) []byte {
	b := bytes.Join(body, nil)
	return append(binary.BigEndian.AppendUint32(nil, uint32(8+len(b))), append([]byte(kind), b...)...)
}

// An MP4 file's audio is its mdat payload, wherever the moov box sits and
// however big its tags are.
func TestMP4(t *testing.T) {
	ftyp := box("ftyp", []byte("M4A \x00\x00\x00\x00"))
	audio := frames(5, 10)
	moov := func(title string) []byte {
		return box("moov", box("mvhd", make([]byte, 100)), box("udta", box("meta", make([]byte, 4), box("ilst", box("\xa9nam", box("data", make([]byte, 8), []byte(title)))))))
	}
	want := hash(t, join(ftyp, moov("A"), box("mdat", audio)))
	if want.Format != audiohash.MP4 || want.Size != int64(len(audio)) {
		t.Fatalf("%+v", want)
	}
	for name, file := range map[string][]byte{
		"longer title": join(ftyp, moov("A much longer title"), box("free", make([]byte, 64)), box("mdat", audio)),
		"moov last":    join(ftyp, box("mdat", audio), moov("B")),
		"two mdats":    join(ftyp, moov("C"), box("mdat", audio[:1000]), box("mdat", audio[1000:])),
		"ID3v1 after":  join(ftyp, moov("D"), box("mdat", audio), v1("T")),
	} {
		if got := hash(t, file); got.Digest != want.Digest {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := hash(t, join(ftyp, moov("A"), box("mdat", frames(6, 10)))); got.Digest == want.Digest {
		t.Errorf("other audio: same digest")
	}
}

func flacBlock(kind byte, last bool, body []byte) []byte {
	if last {
		kind |= 0x80
	}
	return append([]byte{kind, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}, body...)
}

// A FLAC file's audio is everything after its metadata blocks but tags.
func TestFLAC(t *testing.T) {
	audio := frames(7, 10)
	streaminfo := flacBlock(0, false, make([]byte, 34))
	comment := func(s string, last bool) []byte { return flacBlock(4, last, []byte(s)) }
	want := hash(t, join([]byte("fLaC"), streaminfo, comment("TITLE=A", true), audio))
	if want.Format != audiohash.FLAC || want.Size != int64(len(audio)) {
		t.Fatalf("%+v", want)
	}
	for name, file := range map[string][]byte{
		"padding":   join([]byte("fLaC"), streaminfo, comment("TITLE=Longer", false), flacBlock(1, true, make([]byte, 8192)), audio),
		"ID3 first": join(v23Tag(frame23("TIT2", "T")), []byte("fLaC"), streaminfo, comment("TITLE=A", true), audio),
		"ID3v1":     join([]byte("fLaC"), streaminfo, comment("TITLE=A", true), audio, v1("T")),
	} {
		if got := hash(t, file); got.Digest != want.Digest {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// chunk is a RIFF or AIFF chunk, padded to an even length.
func chunk(order binary.AppendByteOrder, id string, body []byte) []byte {
	b := append(append([]byte(id), order.AppendUint32(nil, uint32(len(body)))...), body...)
	if len(body)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

// A WAV or AIFF file's audio is its sample data, whatever other chunks,
// tags among them, it holds.
func TestWAVAndAIFF(t *testing.T) {
	le, be := binary.LittleEndian, binary.BigEndian
	samples := frames(9, 4)
	riff := func(chunks ...[]byte) []byte {
		return chunk(le, "RIFF", join(append([][]byte{[]byte("WAVE")}, chunks...)...))
	}
	form := func(chunks ...[]byte) []byte {
		return chunk(be, "FORM", join(append([][]byte{[]byte("AIFF")}, chunks...)...))
	}
	id3 := v23Tag(frame23("TIT2", "T"))

	fmtChunk := chunk(le, "fmt ", make([]byte, 16))
	w := hash(t, riff(fmtChunk, chunk(le, "data", samples)))
	tagged := riff(fmtChunk, chunk(le, "LIST", []byte("INFOINAM\x05\x00\x00\x00Name\x00")), chunk(le, "data", samples), chunk(le, "id3 ", id3))
	if got := hash(t, tagged); got.Digest != w.Digest || w.Format != audiohash.WAV || w.Size != int64(len(samples)) {
		t.Errorf("WAV: %+v, want %+v", got, w)
	}
	comm := chunk(be, "COMM", make([]byte, 18))
	ssnd := chunk(be, "SSND", append(make([]byte, 8), samples...))
	a := hash(t, form(comm, ssnd))
	if got := hash(t, form(comm, chunk(be, "ID3 ", id3), ssnd)); got.Digest != a.Digest || a.Format != audiohash.AIFF || a.Size != int64(len(samples)) {
		t.Errorf("AIFF: %+v, want %+v", got, a)
	}
	if a.Digest != w.Digest {
		t.Errorf("the same samples in WAV and AIFF: %v and %v", w.Digest, a.Digest)
	}
}

// A file in no format read is an error.
func TestUnknown(t *testing.T) {
	if _, err := audiohash.Bytes(join([]byte("OggS"), make([]byte, 5000)), audiohash.XXH128); !errors.Is(err, audiohash.ErrUnknownFormat) {
		t.Errorf("Ogg: %v", err)
	}
}

// Each algorithm's hex is what its command-line tool prints for the same
// bytes: a file with no tags and no info frame is all audio.
func TestMatchesSumTools(t *testing.T) {
	audio := frames(11, 40)
	path := filepath.Join(t.TempDir(), "a.mp3")
	if err := os.WriteFile(path, audio, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		alg  audiohash.Algorithm
		tool []string
	}{
		{audiohash.XXH128, []string{"xxh128sum"}},
		{audiohash.SHA256, []string{"shasum", "-a", "256"}},
	} {
		r, err := audiohash.File(path, c.alg)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Digest.String(); !strings.HasPrefix(got, c.alg.String()+":") || len(r.Digest.Bytes()) != c.alg.Size() {
			t.Errorf("%v: digest %s", c.alg, got)
		}
		if _, err := exec.LookPath(c.tool[0]); err != nil {
			t.Logf("%s not installed", c.tool[0])
			continue
		}
		out, err := exec.Command(c.tool[0], append(c.tool[1:], path)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		if want, _, _ := strings.Cut(string(out), " "); r.Digest.Hex() != want {
			t.Errorf("%v: %s, %s prints %s", c.alg, r.Digest.Hex(), c.tool[0], want)
		}
	}
}

// Digests of different algorithms never compare equal, and the names
// parse back.
func TestAlgorithms(t *testing.T) {
	a, _ := audiohash.Bytes(frames(1, 3), audiohash.XXH128)
	b, _ := audiohash.Bytes(frames(1, 3), audiohash.SHA256)
	if a.Digest == b.Digest || a.Digest.Algorithm() != audiohash.XXH128 || b.Digest.Algorithm() != audiohash.SHA256 {
		t.Errorf("%v %v", a.Digest, b.Digest)
	}
	for _, alg := range []audiohash.Algorithm{audiohash.XXH128, audiohash.SHA256} {
		if got, err := audiohash.ParseAlgorithm(alg.String()); got != alg || err != nil {
			t.Errorf("%v: %v %v", alg, got, err)
		}
	}
	if _, err := audiohash.ParseAlgorithm("md5"); err == nil {
		t.Errorf("md5 parsed")
	}
	if _, err := audiohash.Bytes(frames(1, 3), audiohash.Algorithm(9)); err == nil {
		t.Errorf("algorithm 9 hashed")
	}
}

// File refuses what isn't a regular file, and names the path in errors.
func TestFileErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := audiohash.File(dir, audiohash.XXH128); !errors.Is(err, audiohash.ErrNotRegular) {
		t.Errorf("directory: %v", err)
	}
	missing := filepath.Join(dir, "missing.mp3")
	if _, err := audiohash.File(missing, audiohash.XXH128); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("missing: %v", err)
	}
	ogg := filepath.Join(dir, "a.ogg")
	if err := os.WriteFile(ogg, join([]byte("OggS"), make([]byte, 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := audiohash.File(ogg, audiohash.XXH128); !errors.Is(err, audiohash.ErrUnknownFormat) || !strings.Contains(err.Error(), ogg) {
		t.Errorf("ogg: %v", err)
	}
}

// A file with no audio has no hash: hashes of nothing would all be equal.
func TestNoAudio(t *testing.T) {
	le, be := binary.LittleEndian, binary.BigEndian
	ftyp := box("ftyp", []byte("M4A \x00\x00\x00\x00"))
	for name, file := range map[string][]byte{
		"empty":               nil,
		"tags alone":          join(v23Tag(frame23("TIT2", "T")), v1("T")),
		"MP4 with no mdat":    join(ftyp, box("moov", box("mvhd", make([]byte, 100)))),
		"WAV with no data":    chunk(le, "RIFF", join([]byte("WAVE"), chunk(le, "fmt ", make([]byte, 16)))),
		"AIFF with no SSND":   chunk(be, "FORM", join([]byte("AIFF"), chunk(be, "COMM", make([]byte, 18)))),
		"FLAC metadata alone": join([]byte("fLaC"), flacBlock(0, true, make([]byte, 34))),
	} {
		if r, err := audiohash.Bytes(file, audiohash.XXH128); !errors.Is(err, audiohash.ErrNoAudio) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

// An MP4 box with a size that can't be right hides where the boxes after
// it start: before any mdat box the file has no hash, since what comes
// before the break isn't the whole audio; after one, the audio found is
// hashed and the rest flagged as junk.
func TestMP4BrokenBox(t *testing.T) {
	ftyp := box("ftyp", []byte("M4A \x00\x00\x00\x00"))
	broken := []byte{0, 0, 0, 4, 'f', 'r', 'e', 'e'}
	for _, audio := range [][]byte{frames(1, 10), frames(2, 10)} {
		if r, err := audiohash.Bytes(join(ftyp, broken, box("mdat", audio)), audiohash.XXH128); !errors.Is(err, audiohash.ErrDamaged) {
			t.Errorf("broken before mdat: %+v %v", r, err)
		}
	}
	audio := frames(1, 10)
	want := hash(t, join(ftyp, box("mdat", audio)))
	if got := hash(t, join(ftyp, box("mdat", audio), broken)); got.Digest != want.Digest || got.Flags != audiohash.Junk {
		t.Errorf("broken after mdat: %+v", got)
	}
}

// A WAV or AIFF audio chunk that claims more than the file holds stops
// where the tags at the end start: a tag appended there is left out.
func TestChunkOverrun(t *testing.T) {
	le, be := binary.LittleEndian, binary.BigEndian
	samples := frames(9, 4)
	fmtChunk := chunk(le, "fmt ", make([]byte, 16))
	// A data chunk header claiming 1000 bytes more than follow.
	data := join([]byte("data"), le.AppendUint32(nil, uint32(len(samples)+1000)), samples)
	wav := join([]byte("RIFF"), le.AppendUint32(nil, uint32(4+len(fmtChunk)+len(data)+1000)), []byte("WAVE"), fmtChunk, data)
	ssnd := join([]byte("SSND"), be.AppendUint32(nil, uint32(8+len(samples)+1000)), make([]byte, 8), samples)
	comm := chunk(be, "COMM", make([]byte, 18))
	aiff := join([]byte("FORM"), be.AppendUint32(nil, uint32(4+len(comm)+len(ssnd)+1000)), []byte("AIFF"), comm, ssnd)
	want := hash(t, samples)
	for name, file := range map[string][]byte{
		"WAV":               wav,
		"WAV, ID3v1":        join(wav, v1("One")),
		"WAV, APE, ID3v1":   join(wav, apeTag("Title", "Two"), v1("Two")),
		"AIFF":              aiff,
		"AIFF, ID3v1":       join(aiff, v1("Three")),
		"AIFF, ID3v2.4 end": join(aiff, v24Appended(frame24("TIT2", "Four"))),
	} {
		got := hash(t, file)
		if got.Digest != want.Digest || got.Size != int64(len(samples)) || got.Flags != audiohash.Truncated {
			t.Errorf("%s: %+v, want %v", name, got, want.Digest)
		}
	}
}

// An RF64 file is a WAV file whose sizes are in its ds64 chunk.
func TestRF64(t *testing.T) {
	le := binary.LittleEndian
	samples := frames(9, 4)
	fmtChunk := chunk(le, "fmt ", make([]byte, 16))
	w := hash(t, chunk(le, "RIFF", join([]byte("WAVE"), fmtChunk, chunk(le, "data", samples))))
	ds64 := chunk(le, "ds64", join(le.AppendUint64(nil, 0), le.AppendUint64(nil, uint64(len(samples))), make([]byte, 12)))
	data := join([]byte("data\xff\xff\xff\xff"), samples)
	rf64 := join([]byte("RF64\xff\xff\xff\xffWAVE"), ds64, fmtChunk, data, chunk(le, "LIST", []byte("INFO")))
	if got := hash(t, rf64); got.Digest != w.Digest || got.Format != audiohash.WAV || got.Flags != 0 {
		t.Errorf("RF64: %+v, want %v", got, w.Digest)
	}
}

// Containers of other formats are unknown, even holding MPEG frames, as
// video files with an MP3 sound track do.
func TestForeignContainers(t *testing.T) {
	le := binary.LittleEndian
	audio := frames(1, 30)
	for name, file := range map[string][]byte{
		"AVI":      chunk(le, "RIFF", join([]byte("AVI "), chunk(le, "movi", audio))),
		"RF64 AVI": join([]byte("RF64\xff\xff\xff\xffAVI "), audio),
		"Wave64":   join([]byte("riff\x2e\x91\xcf\x11\xa5\xd6\x28\xdb\x04\xc1\x00\x00"), make([]byte, 24), audio),
		"Ogg":      join([]byte("OggS\x00\x02"), make([]byte, 22), audio),
		"Matroska": join([]byte("\x1a\x45\xdf\xa3\x9f"), make([]byte, 31), audio),
		"ASF":      join([]byte("\x30\x26\xb2\x75\x8e\x66\xcf\x11\xa6\xd9\x00\xaa\x00\x62\xce\x6c"), make([]byte, 14), audio),
		"8SVX":     join([]byte("FORM\x00\x00\x30\x008SVX"), audio),
		"ID3, AVI": join(v23Tag(frame23("TIT2", "T")), chunk(le, "RIFF", join([]byte("AVI "), audio))),
	} {
		if r, err := audiohash.Bytes(file, audiohash.XXH128); !errors.Is(err, audiohash.ErrUnknownFormat) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

// An info frame is left out wherever it sits: two streams joined end to
// end hash the same with a tag between them or with nothing, and a join
// shows as joined only with audio on both sides of it.
func TestJoinedStreams(t *testing.T) {
	a, b := frames(1, 20), frames(2, 20)
	tag := v23Tag(frame23("TIT2", "Second"))
	want := hash(t, join(a, b))
	for _, c := range []struct {
		name  string
		file  []byte
		flags audiohash.Flags
	}{
		{"cat", join(infoFrame(1), a, infoFrame(2), b), audiohash.Joined},
		{"tag between", join(infoFrame(1), a, tag, infoFrame(2), b), audiohash.Joined},
		{"tag, no info frames", join(a, tag, b), audiohash.Joined},
		{"tag before the first frame", join([]byte("junk junk"), tag, a, b), audiohash.Gap},
		{"tag after the last frame", join(a, b, tag, make([]byte, 50)), audiohash.Gap},
		{"info frame last", join(a, b, infoFrame(3)), 0},
	} {
		got := hash(t, c.file)
		if got.Digest != want.Digest || got.Flags != c.flags {
			t.Errorf("%s: %v %v, want %v %v", c.name, got.Digest, got.Flags, want.Digest, c.flags)
		}
	}
}

// flacFrame is a FLAC frame of 4096 stereo 16-bit samples at 44.1 kHz,
// numbered n (under 128), its subframes n bytes of random data from
// seed, with a valid CRC-8 and CRC-16.
func flacFrame(seed uint64, n, size int) []byte {
	r := rand.New(rand.NewPCG(seed, uint64(n)))
	f := []byte{0xFF, 0xF8, 0xC9, 0x18, byte(n)}
	f = append(f, byte(testCRC(f, 8, 0x07)))
	for range size {
		f = append(f, byte(r.Uint32()))
	}
	c := testCRC(f, 16, 0x8005)
	return append(f, byte(c>>8), byte(c))
}

// flacFrames is n FLAC frames from seed, of varied sizes.
func flacFrames(seed uint64, n int) []byte {
	var b []byte
	for i := range n {
		b = append(b, flacFrame(seed, i, 900+i*37)...)
	}
	return b
}

// testCRC is a CRC of the given width and polynomial, most significant
// bit first, from 0, bit by bit.
func testCRC(b []byte, width int, poly uint32) uint32 {
	var c uint32
	top := uint32(1) << (width - 1)
	mask := top<<1 - 1
	for _, x := range b {
		c ^= uint32(x) << (width - 8)
		for range 8 {
			if c&top != 0 {
				c = c<<1 ^ poly
			} else {
				c <<= 1
			}
			c &= mask
		}
	}
	return c
}

// A FLAC file's audio ends with its last whole frame: tag leftovers and
// zeros after it are left out, and a last frame cut short too.
func TestFLACTail(t *testing.T) {
	audio := flacFrames(3, 12)
	head := join([]byte("fLaC"), flacBlock(0, false, make([]byte, 34)), flacBlock(4, true, []byte("TITLE=A")))
	want := hash(t, join(head, audio))
	if want.Size != int64(len(audio)) || want.Flags != 0 {
		t.Fatalf("%+v", want)
	}
	last := flacFrame(3, 12, 1200)
	for _, c := range []struct {
		name  string
		file  []byte
		flags audiohash.Flags
	}{
		{"ID3v1", join(head, audio, v1("T")), 0},
		{"two ID3v1", join(head, audio, v1("Old"), v1("New")), audiohash.Junk},

		{"APE leftovers, ID3v1", join(head, audio, []byte("APETAGEX\xd0\x07\x00\x00"), make([]byte, 20), v1("T")), audiohash.Junk},
		{"cut last frame", join(head, audio, last[:600]), audiohash.Truncated},
		{"cut last frame, ID3v1", join(head, audio, last[:600], v1("T")), audiohash.Truncated},
	} {
		got := hash(t, c.file)
		if got.Digest != want.Digest || got.Flags != c.flags {
			t.Errorf("%s: %v %d %v, want %v %d %v", c.name, got.Digest, got.Size, got.Flags, want.Digest, want.Size, c.flags)
		}
	}
	// A zero byte right after the last frame reads the same as the last
	// byte of a CRC ending in 0x00, and is kept.
	zeros := hash(t, join(head, audio, make([]byte, 300)))
	if one := hash(t, join(head, audio, []byte{0}, v1("T"))); zeros.Digest != one.Digest || zeros.Size != int64(len(audio)+1) || zeros.Flags != audiohash.Junk {
		t.Errorf("zeros: %+v, want %+v", zeros, one)
	}
	if got := hash(t, join(head, audio, last)); got.Digest == want.Digest || got.Size != int64(len(audio)+len(last)) {
		t.Errorf("a frame more: %+v", got)
	}
}

// Sum refuses a negative size.
func TestSumNegative(t *testing.T) {
	if _, err := audiohash.Sum(bytes.NewReader(nil), -1, audiohash.XXH128); err == nil {
		t.Errorf("no error")
	}
}

// A last FLAC frame whose CRC-16 ends in a 0x00 byte is hashed whole,
// with or without tags after it.
func TestFLACZeroCRC(t *testing.T) {
	head := join([]byte("fLaC"), flacBlock(0, true, make([]byte, 34)))
	var last []byte
	for size := 500; last == nil; size++ {
		if f := flacFrame(4, 5, size); f[len(f)-1] == 0 {
			last = f
		}
	}
	audio := join(flacFrames(4, 5), last)
	for name, file := range map[string][]byte{
		"clean": join(head, audio),
		"ID3v1": join(head, audio, v1("T")),
		"APE":   join(head, audio, apeTag("Title", "T")),
	} {
		if got := hash(t, file); got.Size != int64(len(audio)) || got.Flags != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
