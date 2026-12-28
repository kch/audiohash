# Working on audiohash

`audiohash` hashes the audio in music files, leaving out their tags. The
README says what it does for people; this file says how it's built and the
rules for changing it.

## Hard rules

- Read only. Nothing opens a file for writing, and nothing you run while
  working on it may write to, move or delete anything in a music library.
  Music archives may be mounted read-only; test on synthetic fixtures.
- Report, don't guess. A file in no format read is an error
  (`ErrUnknownFormat`), not a hash of whatever bytes it holds; so is a file
  with no audio (`ErrNoAudio`), and an MP4 file broken before its audio
  (`ErrDamaged`): a hash of nothing, or of part of a file, would match
  files that differ.
- A hash means the same thing in every version. Changing which bytes count
  as audio changes every hash stored anywhere: it needs a reason strong
  enough for that, and a line in the README.

## Design

- **Functional Core, Imperative Shell** (Gary Bernhardt). `Bytes` is the
  core: a whole file in, a `Result` out, no I/O. Under it, `layoutOf` decides
  which byte ranges are audio from the tag regions and the file's structure
  (`layout.go`: MP4 boxes, RIFF and AIFF chunks; `mpeg.go`: the MPEG frame
  walk), and `Bytes` hashes those ranges. `File` is the shell: it opens the
  file read-only, maps it into memory (`mmap_unix.go`, read in whole
  elsewhere) and calls `Bytes`. `cmd/audiohash` only parses arguments, reads
  file lists, runs workers and prints.
- **Making Impossible States Impossible** (Richard Feldman). `Digest` keeps
  its algorithm with its bytes, so digests of different algorithms never
  compare equal; `Format`, `Algorithm` and `Flags` are typed values, not
  strings; a `frameHeader` exists only for a header whose fields are valid.
- The library never prints, exits or reads stdin, and every exported
  identifier is documented.

## How audio is found

1. `regions.FindWith` from 7A65 finds the tag regions.
2. The bytes after the tags at the start pick the format: a FLAC metadata
   region, `ftyp` (MP4), `RIFF`, `RF64` or `BW64` with `WAVE`, `FORM` with
   `AIFF` or `AIFC`. The magic of other containers (`foreign` in
   `layout.go`: other RIFF and FORM types, Wave64, Ogg, EBML, ASF) is
   `ErrUnknownFormat`, since video files hold chains of MPEG headers.
   Anything else is taken for MPEG audio.
3. MP3 and FLAC: `regions.MidTags` adds tags in the middle (it reads the
   whole file); the audio is what no region covers. For MP3 each stretch is
   walked frame by frame: a sync found by searching counts only when three
   valid headers of one stream (same version, layer, sample rate) chain
   from it, or a shorter chain ends exactly at the stretch's end; after that
   each next header must be valid and of the same stream, or the walk
   searches again. Any frame that holds a Xing, Info or VBRI tag is left
   out. `joined` is raised for a mid tag or an info frame with hashed audio
   both before and after it.
4. FLAC (`flac.go`): each stretch ends where its last whole frame does.
   A FLAC frame header has no length; a frame ends where the CRC-16 from
   its header turns 0. The headers nearest the stretch's end are tried
   (bounded: `flacTail`, `flacTries`) and the bytes after the last close
   are junk, or a cut frame when a header starts them. The frames before
   are not walked: that would take a CRC over every byte, and the leftovers
   seen in real files sit after the last frame. With no frame found the
   stretch is kept whole.
5. MP4: every top-level `mdat` box's payload; a broken box before the first
   `mdat` is `ErrDamaged`. WAV, AIFF: the first sample data chunk, cut where
   the tags at the end start; RF64 takes the data size from `ds64`.
6. Nothing left to hash is `ErrNoAudio`, never a digest.

The info frame is left out rather than hashed with fields zeroed: it holds
no audio, and VBR repair tools add or rebuild it whole. Over 69 MP3 pairs
from two iTunes libraries that differ in their bytes, iTunes never changed
it; every pair that differed there was a different encode.

## The 7A65 dependency

The tag regions come from the package `github.com/kch/7A65/regions`, the
region finder of the `tags` reader, plain Go with no Roc. `go.mod`
requires a commit of 7A65; to work on both at once, add
`replace github.com/kch/7A65 => ../7A65` locally and don't commit it.

Known limit: `regions` copies each tag's bytes out of the file, though
`File` has it mapped. A file with a huge tag (an ID3v2 tag may declare up
to 256 MB) costs that much memory per worker. Fixing it means a regions
API that hands back offsets alone.

## Building and testing

    go build ./cmd/audiohash
    go test ./...

Tests build every fixture in code: MPEG frames of random data under every
kind of tag, MP4, FLAC, WAV and AIFF files. `TestMatchesSumTools` checks
the hex against `xxh128sum` and `shasum -a 256` when they're installed.

Real files: compare the output over a list before and after a change. An
unchanged output is the bar for any refactor.

## Style

- `gofmt`, small functions.
- Comments say what the code does and why, never what it used to do.
- American spelling. No em dashes in code, docs or commit messages.

## Commits

Subject `area[, area]: summary`: lowercase, imperative, no period at the
end. The area is the changed package's path relative to the module
(`audiohash` for the root package, `cmd/audiohash`), a top-level directory
(`doc`), or `all`. The body is wrapped at 72 columns and reads like a
release note: what changes for people using the tool or the library, and
why, not how the code changed. The last line is the `Co-Authored-By`
trailer when an agent wrote the change.

`.githooks/commit-msg` checks the subject and the line lengths. A fresh
clone turns it on once with:

    git config core.hooksPath .githooks

That turns off the hooks in `.git/hooks`. A checkout that keeps hooks of
its own there runs this one from `.git/hooks/commit-msg` instead:

    #!/bin/sh
    exec "$(git rev-parse --show-toplevel)/.githooks/commit-msg" "$@"
