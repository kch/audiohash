//go:build !unix

package audiohash

import "os"

// mapFile reads size bytes of f into memory, where mapping isn't offered.
func mapFile(f *os.File, size int64) ([]byte, func(), error) {
	return readFile(f, size)
}
