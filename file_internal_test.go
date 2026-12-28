package audiohash

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A panic that isn't a memory fault is an internal error, not a read
// error.
func TestFilePanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mp3")
	if err := os.WriteFile(path, []byte("ID3"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(f func([]byte, Algorithm) (Result, error)) { hashBytes = f }(hashBytes)
	hashBytes = func([]byte, Algorithm) (Result, error) { panic("a bug") }
	_, err := File(path, XXH128)
	var pe *fs.PathError
	if !errors.Is(err, ErrInternal) || errors.As(err, &pe) {
		t.Errorf("%v", err)
	}
}
