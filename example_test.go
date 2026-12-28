package audiohash_test

import (
	"fmt"
	"log"

	"github.com/kch/audiohash"
)

// Two copies of a song, one tagged and one not, have the same hash.
func ExampleBytes() {
	audio := frames(1, 10)
	tagged := join(v23Tag(frame23("TIT2", "A Title")), audio, v1("A Title"))
	for _, file := range [][]byte{audio, tagged} {
		res, err := audiohash.Bytes(file, audiohash.XXH128)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(res.Digest, res.Size, res.Flags)
	}
	// Output:
	// xxh128:68cc8a760e71fa61b2e101beefd6751f 4170 -
	// xxh128:68cc8a760e71fa61b2e101beefd6751f 4170 -
}

func ExampleFile() {
	res, err := audiohash.File("song.mp3", audiohash.SHA256)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Digest, res.Format, res.Size, res.Flags)
}
