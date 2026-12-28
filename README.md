# audiohash

`audiohash` hashes the audio in a music file and leaves out its tags, so
copies of a file that differ only in their tags hash the same: retagged in
iTunes, a new cover, more padding, an ID3v1 tag added at the end. It finds
duplicates that a whole-file checksum misses.

It reads MP3, MP4 (m4a, m4b, m4p), FLAC, WAV (RF64 and BW64 too) and AIFF,
and never writes to the files it reads. Files in other containers are an
"unknown audio format" error, even when MPEG frames sit inside them, as in
a video with an MP3 sound track: AVI and other RIFF types, Sony Wave64,
Ogg, Matroska and WebM, ASF (WMA, WMV), and FORM files other than AIFF.

    $ audiohash song.mp3 "copy of song.mp3"
    xxh128:601984cdb1fbdb6200d6a6de046d0a50	6362801	-	song.mp3
    xxh128:601984cdb1fbdb6200d6a6de046d0a50	6362801	gap	copy of song.mp3

One line per file, tab-separated: the hash with its algorithm as a prefix,
the number of audio bytes hashed, flags (or `-`) and the path. With no file
arguments it reads a list from stdin, one per line or NUL-separated:
`fd -e mp3 | audiohash`. `-a sha256` picks SHA-256 over the default XXH128;
`-j N` reads N files at once (8 by default). The hex after the prefix is what
`xxh128sum` or `shasum -a 256` print for the audio bytes alone.

A path that holds a tab, a newline or a carriage return, or that starts
with a double quote, would break its line, so it is printed quoted the way
Go quotes a string (`"a\tb.mp3"`, with `\"` and `\\` escaped too);
Go's `strconv.Unquote` gives the path back. Every other path is printed as
it is, and never starts with a quote.

A file with no audio has no hash: an empty file, a file of tags alone, an
MP4 file with no `mdat` box, a WAV or AIFF file with no sample data, a FLAC
file of metadata alone. A hash of nothing would make all of them equal, so
each is an error, "no audio".

Errors go to stderr, and the other files are still read. The exit status is
0 when every file was hashed, 1 when a file holds no audio, 65 when one is
in no format it reads or its structure is broken before any audio, 66 when
one can't be opened, 74 when reading one or writing the output fails, 70
for a fault inside audiohash, 64 for bad usage. When several things go
wrong, the most serious wins, in the reverse of that order. A list on stdin
is read whenever stdin isn't a terminal, so `audiohash </dev/null` reads an
empty list and exits 0. With `-0` the list is NUL-separated and each path
is taken whole; a list of lines drops a CRLF line end's carriage return.

## What counts as audio

- **MP3**: the MPEG frames between the tags. Every tag the
  [tags](https://github.com/kch/7A65) region finder knows is left out: ID3v2
  at the start, stacked, after a gap, appended or in the middle of the file,
  APE, Lyrics3, ID3v1, Enhanced TAG. So are bytes that aren't frames (zeros
  or junk a tagger left after a tag, junk before an ID3v1 tag), a last frame
  cut short, and the encoder's info frame (Xing, Info or VBRI), which holds
  no audio and which repair and gain tools rewrite, wherever it sits: two
  files joined end to end hold one in the middle.
- **MP4**: the payload of every `mdat` box. Tags live in `moov`, along with
  sample tables whose offsets move when the tags grow. A box with a size
  that can't be right before the first `mdat` hides where the audio is, and
  the file is an error ("damaged file structure"); after one, the boxes past
  it are junk.
- **FLAC**: everything after the metadata blocks, but tags, up to the end
  of the last whole frame: tag leftovers or zeros after it, and a last frame
  cut short, are left out. The first of those zeros is kept: it can't be
  told apart from a frame whose CRC ends in a zero byte. A FLAC frame's
  header doesn't give its length, so finding where it ends takes a CRC over
  it; audiohash finds the end of the last frame that way and hashes the
  bytes before it as they are, rather than walking every frame of the
  stream.
- **WAV**: the `data` chunk's payload. **AIFF**: the `SSND` chunk's samples.
  Either stops where the tags at the end of the file start, when the chunk
  claims more bytes than lie before them.

### Changes to what counts as audio

A hash means the same thing in every version, so a change to which bytes
count as audio is listed here, with the files whose hash it changes:

- An MP3 info frame after the first frame of a stream is left out, as the
  first one always was: files joined with nothing between them, or with
  frames before the encoder's info frame.
- A FLAC file's bytes after its last whole frame are left out.
- A WAV or AIFF audio chunk that runs past the start of the tags at the
  end is cut there.
- A file with no audio has no hash, where it had the hash of no bytes.

## Flags

Flags never change the hash: two files with the same hash have the same
audio, whatever their flags. They say what audiohash had to step over to
find the audio, which tells you something about the file itself.

| Flag | What it found | What it usually means |
|---|---|---|
| `gap` | bytes between a tag and the first MPEG frame | padding or junk a tagger left; harmless |
| `junk` | bytes between or after the MP3 frames, or after the last FLAC frame, that aren't frames, or a broken MP4 box after the audio | leftovers, harmless when few; damage when the file is full of them |
| `truncated` | the last frame or audio chunk runs past the end of the file, or into the tags at its end | for MP3 and FLAC, often just a cut last frame, milliseconds; for MP4, WAV and AIFF, or a big gap in length, an interrupted download or copy |
| `joined` | a tag or an MP3 info frame in the middle of the audio, with audio before and after it | two files glued end to end: one file, two tracks |

To list the files worth a look:

    fd -e mp3 | audiohash | awk -F'\t' '$3 ~ /truncated|joined/'

## What it can't catch

The hash is of the stored bytes. The same song encoded twice, at another
bitrate, with another encoder, or ripped again, hashes differently; finding
those takes a hash of the decoded audio or an acoustic fingerprint. So do
files whose audio a tool changed in place, such as MP3Gain adjusting each
frame's gain, and files that are damaged differently.

## Compared with ffmpeg

ffmpeg can hash audio too, two ways:

- `ffmpeg -i FILE -map 0:a -c copy -f hash -` hashes the stored packets.
  It's close to audiohash but not tag-proof: the MP3 info frame and the
  gapless trim it applies can differ between retagged copies, so their
  hashes can differ.
- `ffmpeg -i FILE -map 0:a -f hash -` hashes the decoded audio. That is
  stricter about sound and looser about bytes: copies whose bytes differ
  in ways that don't change the sound hash the same. But it decodes every
  file (tenths of a second each, against audiohash's disk speed), and
  decoders aren't guaranteed to give the same samples across versions, so
  stored hashes can drift.

On 211 pairs of files from two real libraries, audiohash and the decoded
hash agreed on 210; neither ever matched two files whose sound differs.
Use audiohash as the fast pass over everything, the decoded hash for the
pairs audiohash leaves open, and `ffmpeg -v error -i FILE -f null -` to
find damage inside frames, which audiohash, reading only frame headers,
doesn't see. audiohash adds what ffmpeg doesn't report: joined files, the
bytes it skipped, and exactly which ranges it hashed.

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
`Flags`. Errors to test for with `errors.Is`: `ErrNoAudio`,
`ErrUnknownFormat`, `ErrDamaged`, `ErrNotRegular`, and `ErrInternal` for a
fault inside the package. The library never prints, exits or reads stdin.

## License

MIT
