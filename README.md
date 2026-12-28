# audiohash

`audiohash` hashes the audio in a music file and leaves out its tags, so
copies of a file that differ only in their tags hash the same: retagged in
iTunes, a new cover, more padding, an ID3v1 tag added at the end. It finds
duplicates that a whole-file checksum misses.

It reads MP3, MP4 (m4a, m4b, m4p), FLAC, WAV and AIFF, and never writes to
the files it reads.

    $ audiohash song.mp3 "copy of song.mp3"
    xxh128:601984cdb1fbdb6200d6a6de046d0a50	6362801	-	song.mp3
    xxh128:601984cdb1fbdb6200d6a6de046d0a50	6362801	gap	copy of song.mp3

One line per file, tab-separated: the hash with its algorithm as a prefix,
the number of audio bytes hashed, flags (or `-`) and the path. With no file
arguments it reads a list from stdin, one per line or NUL-separated:
`fd -e mp3 | audiohash`. `-a sha256` picks SHA-256 over the default XXH128;
`-j N` reads N files at once (8 by default). The hex after the prefix is what
`xxh128sum` or `shasum -a 256` print for the audio bytes alone.

Errors go to stderr, and the other files are still read. The exit status is
0 when every file was hashed, 65 when a file is in no format it reads, 66
when one can't be opened, 74 when reading one fails, 64 for bad usage.

## What counts as audio

- **MP3**: the MPEG frames between the tags. Every tag the
  [tags](https://github.com/kch/7A65) region finder knows is left out: ID3v2
  at the start, stacked, after a gap, appended or in the middle of the file,
  APE, Lyrics3, ID3v1, Enhanced TAG. So are bytes that aren't frames (zeros
  or junk a tagger left after a tag, junk before an ID3v1 tag), a last frame
  cut short, and the encoder's info frame (Xing, Info or VBRI), which holds
  no audio and which repair and gain tools rewrite.
- **MP4**: the payload of every `mdat` box. Tags live in `moov`, along with
  sample tables whose offsets move when the tags grow.
- **FLAC**: everything after the metadata blocks, but tags.
- **WAV**: the `data` chunk's payload. **AIFF**: the `SSND` chunk's samples.

## Flags

- `joined`: an ID3v2 tag in the middle of the audio, as files joined end to
  end have
- `gap`: bytes before the first MPEG frame after a tag were left out
- `junk`: bytes between or after MPEG frames that aren't frames were left
  out, or an MP4 file has a broken box
- `truncated`: the last frame, or the audio chunk, runs past the end
- `no-audio`: nothing was left to hash

## What it can't catch

The hash is of the stored bytes. The same song encoded twice, at another
bitrate, with another encoder, or ripped again, hashes differently; finding
those takes a hash of the decoded audio or an acoustic fingerprint. So do
files whose audio a tool changed in place, such as MP3Gain adjusting each
frame's gain, and files that are damaged differently.

## As a Go library

    import "github.com/kch/audiohash"

    res, err := audiohash.File("song.mp3", audiohash.XXH128)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(res.Digest, res.Format, res.Size, res.Flags)
    // xxh128:601984cdb1fbdb6200d6a6de046d0a50 mp3 6362801 gap

`Bytes` hashes a file already in memory, `Sum` one behind an `io.ReaderAt`.
A `Result` holds the `Digest` (its algorithm, its bytes, `Hex()`, and
`String()` with the prefix), the `Format`, the audio `Ranges` hashed and the
`Flags`. The library never prints, exits or reads stdin.

## License

MIT
