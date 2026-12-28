package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

// TestMain runs the command itself when the test binary is started as it,
// so a test can give it a real stdin.
func TestMain(m *testing.M) {
	if os.Getenv("AUDIOHASH_RUN_MAIN") == "1" {
		main()
	}
	os.Exit(m.Run())
}

// Stdin that isn't a terminal is a file list, even a device: /dev/null
// is an empty list, not a missing one.
func TestDevNullStdin(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "AUDIOHASH_RUN_MAIN=1")
	cmd.Stdin = null
	out, err := cmd.CombinedOutput()
	if err != nil || len(out) > 0 {
		t.Errorf("%v: %q", err, out)
	}
}

// A NUL-separated list keeps every byte of a path; a list of lines drops
// the carriage return of CRLF line ends.
func TestPathList(t *testing.T) {
	if got := pathList([]byte("a\r\x00b\x00"), true); !slices.Equal(got, []string{"a\r", "b"}) {
		t.Errorf("NUL-separated: %q", got)
	}
	if got := pathList([]byte("a\r\nb\n"), false); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("lines: %q", got)
	}
}

// A path that would break the line it ends is printed quoted.
func TestPathField(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a\tb.mp3", "a\nb.mp3", `"q.mp3`, "plain \\ name.mp3"} {
		p := write(t, dir, name, mp3(3, 1))
		var out, errs bytes.Buffer
		if code := run([]string{p}, nil, &out, &errs); code != 0 {
			t.Fatalf("%q: exit %d %s", name, code, errs.String())
		}
		line := strings.TrimSuffix(out.String(), "\n")
		fields := strings.SplitN(line, "\t", 4)
		if strings.Count(out.String(), "\n") != 1 || len(fields) != 4 {
			t.Fatalf("%q: %q", name, out.String())
		}
		got := fields[3]
		if strings.HasPrefix(got, `"`) {
			var err error
			if got, err = strconv.Unquote(got); err != nil {
				t.Fatalf("%q: %v", fields[3], err)
			}
		}
		if got != p {
			t.Errorf("%q: printed %q", name, fields[3])
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// An output that can't be written is an I/O error.
func TestWriteError(t *testing.T) {
	p := write(t, t.TempDir(), "a.mp3", mp3(3, 1))
	var errs bytes.Buffer
	if code := run([]string{p}, nil, failWriter{}, &errs); code != exitIOErr || !strings.Contains(errs.String(), "disk full") {
		t.Errorf("exit %d, %q", code, errs.String())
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
		{fmt.Errorf("x: %w: boom", audiohash.ErrInternal), exitSoftware},
	} {
		if got := exitFor(c.err); got != c.want {
			t.Errorf("%v: %d, want %d", c.err, got, c.want)
		}
	}
	if worse(exitSoftware, exitIOErr) != exitSoftware || worse(exitNoAudio, exitDataErr) != exitDataErr {
		t.Errorf("ranking")
	}
}

// v1Tag is an ID3v1 tag, a file of tags alone.
func v1Tag() []byte {
	b := make([]byte, 128)
	copy(b, "TAG")
	return b
}
