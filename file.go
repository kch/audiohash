package audiohash

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime/debug"
)

// hashBytes is what File hashes a mapped file with: Bytes, a variable so
// a test can make it panic.
var hashBytes = Bytes

// ErrNotRegular is returned by File for a path that isn't a regular file:
// a directory, a device, a FIFO.
var ErrNotRegular = errors.New("not a regular file")

// File hashes the audio in the file at path with alg. It opens the file
// read-only and maps it into memory rather than reading it, where the
// system allows.
//
// A file that can't be opened gives an *fs.PathError with Op "stat" or
// "open" (wrapping ErrNotRegular for one that isn't a regular file); one
// that can't be read, Op "read". A panic inside the package gives
// ErrInternal. Every error names the path.
func File(path string, alg Algorithm) (res Result, err error) {
	// Stat before opening: opening a FIFO blocks until a writer appears.
	if st, err := os.Stat(path); err != nil {
		return Result{}, err
	} else if !st.Mode().IsRegular() {
		return Result{}, &fs.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	f, err := os.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Result{}, &fs.PathError{Op: "read", Path: path, Err: err}
	}
	b, unmap, err := mapFile(f, st.Size())
	if err != nil {
		return Result{}, &fs.PathError{Op: "read", Path: path, Err: err}
	}
	defer unmap()
	// A mapped file that shrinks or fails to read under it faults on
	// access; this turns the fault into a panic recovered as an error. A
	// memory fault's panic value has an Addr method; any other panic is a
	// bug here, not a read error.
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		if _, fault := p.(interface{ Addr() uintptr }); fault {
			res, err = Result{}, &fs.PathError{Op: "read", Path: path, Err: fmt.Errorf("fault reading the mapped file: %v", p)}
			return
		}
		res, err = Result{}, fmt.Errorf("%s: %w: %v", path, ErrInternal, p)
	}()
	res, err = hashBytes(b, alg)
	if err != nil {
		return Result{}, fmt.Errorf("%s: %w", path, err)
	}
	return res, nil
}
