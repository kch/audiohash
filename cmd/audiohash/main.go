// Command audiohash prints a hash of each music file's audio, leaving out
// its tags, so copies that differ only in their tags hash the same. It
// never writes to the files it reads.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"os"
	"strconv"
	"strings"

	"github.com/kch/audiohash"
	"golang.org/x/term"
)

const usage = `usage: audiohash [-a xxh128|sha256] [-j N] [-0] [FILE...]

Hashes the audio in music files, leaving out their tags, so copies that
differ only in their tags (retagged, a new cover, different padding) hash
the same. Reads MP3, MP4 (m4a), FLAC, WAV and AIFF. It only reads the
files, never changes them.

Prints one line per file, tab-separated: the hash with its algorithm as a
prefix (xxh128:<hex>), the number of audio bytes hashed, flags (comma-
separated, or -) and the path. The hex is what xxh128sum or shasum -a 256
print for the audio bytes alone. A path holding a tab, a newline or a
carriage return, or starting with a double quote, is printed quoted, in
Go's syntax, with those escaped.

Flags:
  joined     a tag or an info frame in the middle of the audio, as in
             joined files
  gap        bytes before the first MPEG frame after a tag left out
  junk       bytes that aren't frames, between or after them, left out
  truncated  the last frame or the audio chunk runs past the end

  -a ALG    hash algorithm: xxh128 (default) or sha256
  -j N      read N files at once (default 8)
  -0        file list on stdin is NUL-separated (found by itself too)
  -h        this help

With no FILE, it reads the list of files from stdin, one per line or
NUL-separated: fd -e mp3 | audiohash, or fd -0 -e mp3 | audiohash.

Errors go to stderr, one line per file, and the rest are still read.
Exit status: 0 when every file was hashed, 1 when one holds no audio
(tags alone, empty), 65 when one is in no format read or its structure
is broken, 66 when one can't be opened, 74 when reading one or writing
the output fails, 70 for an internal error, 64 for bad usage; the most
serious wins.
`

// Exit statuses: the BSD sysexits values, and 1 for a file with no audio,
// which sysexits has no value for, the way grep exits 1 when it finds
// nothing.
const (
	exitOK       = 0
	exitNoAudio  = 1  // a file holds no audio
	exitUsage    = 64 // bad arguments
	exitDataErr  = 65 // a file in no format read, or with a broken structure
	exitNoInput  = 66 // a file can't be opened: missing, no permission, not a regular file
	exitSoftware = 70 // a fault inside audiohash
	exitIOErr    = 74 // reading a file or writing the output failed
)

func main() {
	// Stdin holds a file list unless it is a terminal: a pipe, a file, or
	// a device such as /dev/null, which is an empty list.
	var in io.Reader
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		in = os.Stdin
	}
	os.Exit(run(os.Args[1:], in, os.Stdout, os.Stderr))
}

// run is the whole command, returning its exit status. With no FILE
// arguments it reads paths from stdin, when stdin is given.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	alg, jobs, nul := audiohash.XXH128, 8, false
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-h", "--help":
			fmt.Fprint(stdout, usage)
			return exitOK
		case "-0":
			nul = true
		case "-a", "-j":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "audiohash: %s needs a value\n\n%s", a, usage)
				return exitUsage
			}
			i++
			if a == "-a" {
				var err error
				if alg, err = audiohash.ParseAlgorithm(args[i]); err != nil {
					fmt.Fprintf(stderr, "audiohash: %v\n\n%s", err, usage)
					return exitUsage
				}
				continue
			}
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 {
				fmt.Fprintf(stderr, "audiohash: -j needs a number of 1 or more\n\n%s", usage)
				return exitUsage
			}
			jobs = n
		case "--":
			files = append(files, args[i+1:]...)
			i = len(args)
		default:
			if len(a) > 1 && a[0] == '-' {
				fmt.Fprintf(stderr, "audiohash: unknown option %s\n\n%s", a, usage)
				return exitUsage
			}
			files = append(files, a)
		}
	}
	if len(files) == 0 && stdin == nil {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	// An empty list on stdin, as from a search that found nothing, is no
	// files to read, not a usage error.
	if len(files) == 0 {
		listed, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "audiohash: reading the file list: %v\n", err)
			return exitIOErr
		}
		files = pathList(listed, nul)
	}
	status := exitOK
	for i, r := range hashAll(files, jobs, alg) {
		if r.err != nil {
			fmt.Fprintf(stderr, "audiohash: %v\n", r.err)
			status = worse(status, exitFor(r.err))
			continue
		}
		if _, err := fmt.Fprintf(stdout, "%s\t%d\t%s\t%s\n", r.res.Digest, r.res.Size, r.res.Flags, pathField(files[i])); err != nil {
			fmt.Fprintf(stderr, "audiohash: writing the output: %v\n", err)
			return worse(status, exitIOErr)
		}
	}
	return status
}

// pathField is a path as the last field of an output line: as it is,
// unless it holds a byte that would end the field or the line, or starts
// with the double quote that marks a quoted path. Then it is quoted as Go
// quotes a string, which strconv.Unquote reverses.
func pathField(p string) string {
	if strings.ContainsAny(p, "\t\n\r") || strings.HasPrefix(p, `"`) {
		return strconv.Quote(p)
	}
	return p
}

// exitFor is the exit status an error from audiohash.File calls for.
func exitFor(err error) int {
	var pe *fs.PathError
	switch {
	case errors.Is(err, audiohash.ErrInternal):
		return exitSoftware
	case errors.Is(err, audiohash.ErrNoAudio):
		return exitNoAudio
	case errors.Is(err, audiohash.ErrUnknownFormat), errors.Is(err, audiohash.ErrDamaged):
		return exitDataErr
	case errors.Is(err, audiohash.ErrNotRegular), errors.As(err, &pe) && (pe.Op == "stat" || pe.Op == "open"):
		return exitNoInput
	}
	return exitIOErr
}

// worse is the more serious of two exit statuses: an internal error over
// a read or write error over a file that couldn't be opened over a file
// in no known format over a file with no audio.
func worse(a, b int) int {
	rank := map[int]int{exitOK: 0, exitNoAudio: 1, exitDataErr: 2, exitNoInput: 3, exitIOErr: 4, exitSoftware: 5}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// pathList splits a file list: on NUL bytes when it holds any (a path
// can't contain one) or when nul is set, else on newlines, dropping the
// carriage return of a CRLF line end. A NUL-separated path is taken as
// it is, a trailing carriage return included. Empty entries are dropped.
func pathList(b []byte, nul bool) []string {
	sep, cr := "\n", "\r"
	if nul || bytes.IndexByte(b, 0) >= 0 {
		sep, cr = "\x00", ""
	}
	var out []string
	for _, p := range strings.Split(string(b), sep) {
		if p = strings.TrimSuffix(p, cr); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// outcome is one file's result or error.
type outcome struct {
	res audiohash.Result
	err error
}

// hashAll hashes files with up to jobs at once, so waits on the disk
// overlap, and yields the outcomes in the order given, each as soon as it
// and all before it are done.
func hashAll(files []string, jobs int, alg audiohash.Algorithm) iter.Seq2[int, outcome] {
	return func(yield func(int, outcome) bool) {
		done := make([]chan outcome, len(files))
		for i := range done {
			done[i] = make(chan outcome, 1)
		}
		next := make(chan int)
		stop := make(chan struct{})
		defer close(stop)
		for range min(jobs, len(files)) {
			go func() {
				for i := range next {
					res, err := audiohash.File(files[i], alg)
					done[i] <- outcome{res, err}
				}
			}()
		}
		go func() {
			defer close(next)
			for i := range files {
				select {
				case next <- i:
				case <-stop:
					return
				}
			}
		}()
		for i := range files {
			if !yield(i, <-done[i]) {
				return
			}
		}
	}
}
