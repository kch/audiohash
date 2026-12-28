package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kch/audiohash"
)

// mp3 is a file of n MPEG-1 layer III frames at 128 kbit/s, 44.1 kHz,
// their data filled with fill.
func mp3(n int, fill byte) []byte {
	f := bytes.Repeat([]byte{fill}, 417)
	copy(f, []byte{0xFF, 0xFB, 0x90, 0x00})
	return bytes.Repeat(f, n)
}

func write(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Files hash in the order given, from arguments or a list on stdin, each
// line the prefixed digest, the audio size, the flags and the path;
// errors go to stderr and the most serious sets the exit status.
func TestRun(t *testing.T) {
	dir := t.TempDir()
	a := write(t, dir, "a.mp3", mp3(10, 1))
	// An ID3v2.3 tag of one empty TIT2 frame, then zeros before the audio.
	tag := []byte("ID3\x03\x00\x00\x00\x00\x00\x0aTIT2\x00\x00\x00\x00\x00\x00")
	b := write(t, dir, "b.mp3", append(append(tag, make([]byte, 40)...), mp3(10, 1)...))
	ogg := write(t, dir, "c.ogg", append([]byte("OggS"), make([]byte, 100)...))
	missing := filepath.Join(dir, "missing.mp3")

	var out, errs bytes.Buffer
	if code := run([]string{a, b}, nil, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("output %q", out.String())
	}
	fa, fb := strings.Split(lines[0], "\t"), strings.Split(lines[1], "\t")
	if fa[0] != fb[0] || !strings.HasPrefix(fa[0], "xxh128:") || fa[1] != "4170" || fa[2] != "-" || fb[2] != "gap" || fa[3] != a || fb[3] != b {
		t.Errorf("lines %q", lines)
	}

	out.Reset()
	if code := run([]string{"-a", "sha256", "-j", "1", "--", a}, nil, &out, &errs); code != 0 || !strings.HasPrefix(out.String(), "sha256:") {
		t.Errorf("sha256: exit %d, %q", code, out.String())
	}

	out.Reset()
	errs.Reset()
	list := strings.Join([]string{ogg, a, missing}, "\x00")
	if code := run(nil, strings.NewReader(list), &out, &errs); code != exitNoInput {
		t.Errorf("exit %d, want %d", code, exitNoInput)
	}
	if strings.Count(out.String(), "\n") != 1 || !strings.Contains(errs.String(), ogg+": unknown audio format") || !strings.Contains(errs.String(), missing) {
		t.Errorf("stdout %q, stderr %q", out.String(), errs.String())
	}
	if code := run([]string{ogg}, nil, &out, &errs); code != exitDataErr {
		t.Errorf("unknown format: exit %d", code)
	}

	for _, args := range [][]string{{"-a", "md5", a}, {"-j", "0", a}, {"-x"}, {"-a"}, nil} {
		if code := run(args, nil, &out, &errs); code != exitUsage {
			t.Errorf("%q: exit %d", args, code)
		}
	}
	if code := run(nil, strings.NewReader(""), &out, &errs); code != 0 {
		t.Errorf("empty list: exit %d", code)
	}
}

// Each kind of failure has its own exit status.
func TestExitStatus(t *testing.T) {
	dir := t.TempDir()
	tagsOnly := write(t, dir, "tags.mp3", v1Tag())
	empty := write(t, dir, "empty.mp3", nil)
	var out, errs bytes.Buffer
	if code := run([]string{tagsOnly, empty}, nil, &out, &errs); code != exitNoAudio || out.Len() > 0 || strings.Count(errs.String(), "no audio") != 2 {
		t.Errorf("no audio: exit %d, %q %q", code, out.String(), errs.String())
	}
	for _, c := range []struct {
		err  error
		want int
	}{
		{audiohash.ErrNoAudio, exitNoAudio},
		{audiohash.ErrDamaged, exitDataErr},
		{audiohash.ErrUnknownFormat, exitDataErr},
	} {
		if got := exitFor(c.err); got != c.want {
			t.Errorf("%v: %d, want %d", c.err, got, c.want)
		}
	}
	if worse(exitNoAudio, exitDataErr) != exitDataErr {
		t.Errorf("ranking")
	}
}

// v1Tag is an ID3v1 tag, a file of tags alone.
func v1Tag() []byte {
	b := make([]byte, 128)
	copy(b, "TAG")
	return b
}
