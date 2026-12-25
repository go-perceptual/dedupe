# dedupe

Find duplicate and near-duplicate media and documents in a directory tree —
pictures, recordings, video, PDF, Word, Excel, PowerPoint and OpenDocument —
and identical files of every kind.

```
dedupe ~/Downloads
```

Every file is classified by **reading** it, then the passes run:

1. **Identical bytes**, for every file of any type. Files are grouped by size,
   and only same-size files are read in full — two files of different lengths
   cannot have the same bytes.
2. **Same picture, different bytes.** A JPEG re-encoding of a PNG shares no
   bytes with it at all. Uses the
   [PDQ perceptual hash](https://github.com/go-perceptual/pdq): distance 0 is
   the same picture, 30 or less a confident match, unrelated pictures sit
   around 128.
3. **Same recording, different bytes.** The same track as FLAC, MP3, Opus and
   AAC. Uses [chroma](https://github.com/go-perceptual/chroma): 0.9 or more is
   the same recording.
4. **Same video, different bytes.** A 4K release and its 1080p encode. Uses
   [TMK+PDQF](https://github.com/go-perceptual/tmk): 0.7 or more is the same
   video.
5. **Same text, different bytes.** A Word file and its PDF export. See
   [Documents](#documents).

## It never trusts a filename

An extension is a claim by whoever named the file, and the copy this tool
exists to find is often precisely the one that was renamed. Classification
reads the bytes: a film saved as `backup.dat`, a photograph renamed `.thumb`,
an MP3 with no extension at all.

That is not a refinement — it is the fix for a defect. This tool used to
filter on an extension list, so those files were invisible, and **in a
deduplicator an invisible file reads as "no duplicates found"**, which is
indistinguishable from a clean tree.

Measured on a tree holding four encodings of one melody and three scales of
one clip, with two of them deliberately misnamed:

```
walked 11 file(s) under 1 root(s)
classified by content: 2 image(s), 5 recording(s), 4 video(s); 0 not media

SAME RECORDING, DIFFERENT BYTES — 1 group(s)
  133.6 KB recoverable, weakest pair 1.0000
    keep  song.flac (66.0 KB)
      dup renamed-audio.dat (48.3 KB)      ← an M4A called .dat
      dup sub/song-copy.mp3 (47.8 KB)
      dup song.opus (37.5 KB)

SAME VIDEO, DIFFERENT BYTES — 1 group(s)
  21.6 KB recoverable, weakest pair 0.9745
    keep  film.mp4 (56.3 KB)
      dup sub/film-small.mp4 (14.7 KB)
      dup no-extension (6.8 KB)            ← an MP4 with no extension
```

The cost is one open and one 64 KiB read per file in the tree. That is what
buys an answer about the tree rather than about its naming conventions.

## ⛔ It reports. It does not act.

`dedupe` never deletes, moves or links anything, and it has no flag that
would. The output is a list for a person to act on, and `keep`/`dup` beside
each path is advice, not an action.

That is a decision, not an omission. The perceptual passes are **heuristics
with documented false-positive modes** — see *single linkage* below — and a
tool that removes files on the strength of a similarity threshold removes the
wrong file eventually. A test asserts that no acting flag has appeared.

## What the first lines are for

**A scan that found nothing and a scan that read nothing print the same empty
list**, and only the volume read tells them apart. The same reasoning covers
the rest of the counts:

- files that are **not media** are counted, not dropped. If a classifier broke
  and called everything "other", the report would be empty and would read as a
  clean tree.
- files it could not **read** are counted and listed, and the report says
  `INCOMPLETE`. A truncated download is refused by the container rather than
  decoded, and that refusal is surfaced instead of swallowed.
- images skipped as too **featureless** are counted, because a silent skip is
  a lie by omission.

## ⚠ A tree of source checkouts is not a download folder

Measured on a working tree of 7419 images across several hundred git clones:
**1778 identical groups, 452 perceptual ones, 815 MB "recoverable"**. Every
figure is correct, and acting on almost any of them would break something.

The largest group was one committed test fixture, `testdata/renders/
rfc1866.png`, present in fifteen worktrees of the **same repository**. Those
files are duplicates in the only sense this tool can see — identical bytes —
and they are each exactly where they belong.

So: point it at `~/Downloads`, a photo import, a scrape. Over checkouts,
build outputs or anything version-controlled it will faithfully report the
copies that are supposed to be there. This is also why it never deletes.

## Use as a library

The grouping behind the command is importable, so a program with a window can
mark duplicate files without running `dedupe` and parsing its text:

```go
import "github.com/go-perceptual/dedupe/find"

o := find.DefaultOptions() // the flag defaults of the command, exactly
o.Only = find.KindImage    // optional: one pass only (identical files are always listed)
res, err := find.Find(ctx, []string{"/photos"}, o)
if err != nil {
	return err // a missing root, an invalid option, or ctx cancelled
}
for _, g := range res.Exact { // also res.Near, res.Audio, res.Video
	// g.Files[0] is the one to keep; g.Recoverable() is what the rest free.
}
```

`Result` carries the volume read (`Walked`, `Images`, `Recordings`, `Videos`,
`NotMedia`, `Hashed`, `Skipped`), the document results (`SameText`, `Similar`,
`Contained`, `SimilarOmitted`, `ContainedOmitted`, `NotCompared` — none of them
duplicates, see [Documents](#documents)) and the errors (`WalkErrors`, `ReadErrors`)
beside the groups. ⛔ A non-empty error list means the groups are INCOMPLETE,
exactly as the command's report says: check it before reading "no duplicates"
as an answer.

⛔ A file can be in TWO groups. The first file of each `Exact` group (the one
to keep) also goes through the perceptual pass, so that a PNG with a
byte-identical copy can still be matched against its own JPEG. A picture held
as two identical PNGs and two JPEGs therefore comes back as one `Exact` group
of 2 and one `Near` group of 3 that share a file. To show "how many copies of
this file", merge the groups that share a file before counting. Counting each
group on its own gives 2 or 3, never 4.

Cancelling `ctx` stops the scan between files and returns `ctx.Err()` with no
partial result, since a half-scanned tree reads as "fewer duplicates". The
library, like the command, reports and never changes anything on disk.
`go install github.com/go-perceptual/dedupe@latest` installs the command as
before.

## Flags

| flag | default | |
|---|---|---|
| `--threshold` | 20 | largest PDQ distance still called the same picture (0–256) |
| `--min-quality` | 50 | ignore images PDQ scores below this |
| `--audio-threshold` | 0.9 | chroma score at or above which two recordings are the same |
| `--video-threshold` | 0.7 | TMK score at or above which two videos are the same |
| `--audio-seconds` | 180 | compare at most this much of each recording |
| `--video-seconds` | 180 | compare at most this much of each video |
| `--document-threshold` | 0.8 | shingle resemblance at or above which two documents are listed as similar text (never as duplicates) |
| `--containment-threshold` | 0.9 | share of one document found in another at which it is reported as contained (not a duplicate) |
| `--only` | all | run one pass only: `image`, `audio`, `video` or `document` |
| `--min-size` | 1024 | ignore files smaller than this |
| `--workers` | one per CPU | parallel hashers |
| `--exact-only` | off | skip every perceptual pass |

`--min-quality` exists because PDQ reports a quality score precisely so that
featureless images can be filtered out: a blank thumbnail hashes like every
other blank thumbnail, and letting them through turns a cache of empty images
into one enormous false "duplicate" group.

### Why the audio threshold is 0.9 and not 0.7

Measured, not chosen. A chroma feature is a profile of which pitch classes are
present, so two recordings built from the same notes agree substantially even
when they are not the same piece. The same eight-chord melody played
**backwards** scores **0.7064** — the natural-looking 0.7 admits it. With only
**four** chords it scores **0.8176**, because fewer distinct chords means more
of the piece overlaps itself, so the real margin above 0.9 is 0.08 and 0.85
would be wrong too.

### Why the windows exist

`--audio-seconds` and `--video-seconds` are bounds, not preferences.

Chroma features run at roughly 97 float64 a second, so a five-minute track is
about 230 KB and a tree of two thousand tracks would be 460 MB held at once
before any comparison started. Video is bounded for **time** rather than
memory: every frame of every video is resampled to 15 fps and put through PDQ,
and an unbounded pass over a folder of feature films decodes for hours before
printing anything.

⚠ What they cost, stated rather than hidden: two files that differ only
**after** the window are reported as the same, and a clip taken from beyond
the window does not match its source.

## How the video pass stays in memory

TMK's level-2 features are 262 KB a video against 1 KB for level 1, so holding
them for a whole tree is what would make this tool unusable on a real download
folder — five hundred videos is 131 MB before any comparison.

TMK's own documentation calls the level-1 feature *"what a large index
stores"*, and that is the design used as intended: the sweep keeps level 1
only, and level 2 is computed for the pairs that survive. The cost is decoding
a candidate twice, which is the right trade — a tree where few videos match
barely pays it.

The prefilter gate is 0.5, deliberately far below the 0.7 decision, because a
prefilter that sits at the decision threshold starts **making** the decision.
It is a real recall risk rather than a free optimisation, so it is measured:

| level-1 score | |
|---|---|
| a clip vs its half-scale copy | 0.9851 |
| a clip vs its quarter-scale copy | 0.9881 |
| a clip vs an unrelated clip | −0.0829 |

A test fails if a true match's margin above the gate disappears, and fails if
the gate stops rejecting unrelated material — a prefilter that rejects nothing
has not saved anything.

## Documents

⛔ **Text that is alike is never a duplicate.** Only byte-identical files are
duplicates: only they are counted as recoverable, and only for them is a copy to
keep proposed. One word ("shall" / "shall not"), a figure, a header or a formula
can change what a document says while leaving its text almost or exactly the
same.

The text of each document is extracted, normalised (NFKC, case folding;
punctuation and spacing dropped), cut into shingles of 3
consecutive words, and compared. In scripts written without spaces (Chinese,
Japanese, Thai, ...) each character counts as a word. A sketch of each document (its
128 smallest shingle hashes, see [MinHash](https://en.wikipedia.org/wiki/MinHash))
proposes candidate pairs; **every candidate is then verified on the whole
shingle sets**, so a reported score is exact, not an estimate. The sketch can
still miss a pair.

What can change a figure or an answer is not dropped: a decimal or grouping mark
or a slash inside a number (`5/6` is not `5 6`), a minus sign before or after it
(`4500-`) or after a currency code (`EUR-4500`, but not `COVID-19`), the parentheses around a figure alone (`(4,500)` is not `4,500`),
currency and mathematical symbols, `%`, `‰`, digits raised after a digit (`10²`
is not `102`), and check boxes and check marks. This covers the writings listed,
not every way a meaning can hang on punctuation or layout.

| format | what is read |
|---|---|
| PDF | the text of every page |
| `.docx` and macro/template variants | body, footnotes and endnotes; **not** headers, footers or comments |
| `.xlsx` | cell values in sheet order (stored values, not their displayed format) |
| `.pptx` | slide text in slide order; not speaker notes |
| `.odt`, `.ods`, `.odp` | the body of `content.xml`; annotations, notes and tracked deletions excluded |

Three reports, none of them a list of duplicates:

- **same extracted text** — the words are equal, one for one. The files differ,
  and what was not read may differ too.
- **similar text** — resemblance (Jaccard index of the shingle sets) of 0.8 or
  more, pair by pair.
- **one text inside another** — 90 % or more of the smaller document's shingles
  are in the larger: an extract, or an earlier version.

Each pair is shown with the words that differ (at most 8 places of 12 words),
and each file with the parts it holds that were **not read**: headers, footers,
comments, speaker notes, images, charts, diagrams, embedded files, drawings,
annotations, form fields, attachments, imported content (`w:altChunk`),
formulas (those without a stored value are counted), tracked deletions and symbol characters. Two files with the same
text can differ entirely in these.

⛔ **The list is not complete.** It is made from what the reader recognises: in
OOXML the parts declared by content type or relationship and the usual entry
names, in PDF the images of pages and forms, annotations and form fields. What
it does not recognise is not named, so a file shown with no unread part has not
been shown to say only what was compared.

At most 1000 similar pairs and 1000 contained pairs are listed, the most alike
first, and the number left out is printed. Documents with the same text are
grouped, and one of them stands for the group in the pairs.

### How the thresholds were chosen

Measured on generated text (`go test ./document -run TestTheMeasurements -v`
prints the table), resemblance / containment:

| pair | 1-word | 3-word (used) | 5-word |
|---|---|---|---|
| `.docx` and a PDF of the same text | 1.00 / 1.00 | 1.00 / 1.00 | 1.00 / 1.00 |
| 1 word in 100 edited | 0.99 / 1.00 | 0.95 / 0.97 | 0.91 / 0.95 |
| 1 word in 30 edited | 0.97 / 0.97 | 0.82 / 0.90 | 0.72 / 0.84 |
| 1 word in 10 edited | 0.93 / 0.93 | 0.54 / 0.70 | 0.33 / 0.50 |
| unrelated | 0.27 / 0.44 | 0.00 / 0.01 | 0.00 / 0.00 |
| two invoices, one template | 0.84 / 0.92 | **0.75 / 0.85** | 0.67 / 0.80 |
| the first quarter of a text | 0.38 / 1.00 | 0.25 / 1.00 | 0.25 / 1.00 |

Single words do not separate unrelated texts from related ones well. With
3-word shingles 0.8 keeps light edits and leaves the invoices below it. That
margin is small, and an invoice template with 800 words of terms attached scores
**0.954**. No threshold tells such a pair from an edited copy, which is why
neither is called a duplicate.

### Not compared

A document that cannot be compared is listed as **NOT COMPARED** with the
reason. It is never counted as having no duplicate, and identical copies of it
are still found:

- no text (a scanned or image-only document; there is no OCR), or fewer than 30
  distinct shingles;
- text in a PDF that cannot be decoded (no character map);
- a password;
- legacy `.doc`, `.xls`, `.ppt` and other OLE2 files (a reader can be plugged in
  through `find.Options.Extractors`), and RTF;
- a damaged file, an archive with two entries of one name, a reader that
  crashed, or a limit exceeded.

Limits (`document.DefaultLimits`, adjustable through
`find.Options.DocumentLimits`): 64 MiB per file, 32 MiB per unpacked part,
128 MiB unpacked in all, 8192 parts, 2000 pages, 1 Mi cells, 8 MiB of text,
30 s per document, one expansion budget per file whatever its format, 8 MiB for
the directory of an archive. Nothing remote is ever fetched.

A document that runs past its time is reported as not compared, but Go cannot
stop the goroutine that parses it, and the PDF and archive openers take no
context: it runs until it returns. At most 4 documents are parsed at once,
counting those abandoned that way. When all 4 places are held by parsers that
have not returned, the further documents are reported as NOT COMPARED for that
reason and the scan goes on to its end. A long-running program reading hostile
files should still read them in a process it can end.

### Limits of the method

- A spreadsheet and its PDF export are not the same text when the displayed
  format of a number differs from the stored value.
- Text order matters: a wide sheet whose PDF export splits columns over pages
  scores lower than its source.
- `--min-size` (1024 bytes) applies to documents and to identical files alike;
  lower it to include very small files.

### Throughput

`go test -run '^$' -bench . ./document`, one exclusive core of an AMD Ryzen 9
7950X (linux/amd64, Go 1.27.5), generated documents of 2000 words:

| step | time per document |
|---|---|
| read `.docx` | 0.63 ms |
| read `.pptx` | 0.52 ms |
| read `.odt` | 1.1 ms |
| read PDF | 1.3 ms |
| read `.xlsx` | 3.4 ms |
| fingerprint and compare (1000 documents) | 0.40 ms |

The generated files are small and simple; real ones carry styles and images.
No other tool was measured against these figures.

## Single linkage, and what it costs

Near-duplicates are clustered by union-find, shared by all three perceptual
passes: A joins B's group when A is close to **any** member, not to all of
them. A chain of items each close to the next can therefore put the two ends
in one group although they are far apart.

Rather than hide that, each group reports its **worst** pair — the widest
distance for pictures, the lowest score for recordings and video — so a
stretched chain is visible in the output.

## Formats

Pictures: PNG, JPEG and GIF, through Go's own decoders.

Recordings and video come from [go-avkit](https://github.com/go-avkit): MP4,
Matroska/WebM, MPEG-TS, Ogg, WAV, AVI, native FLAC, ADTS and MPEG audio;
H.264 and H.265 video; FLAC, MP3, Opus, AAC-LC and HE-AAC audio.

A WAV holds samples that already **are** PCM, so `go-avkit/decode` refuses
them — rightly, since there is nothing to decode. This tool reads PCM tracks
straight through. The sample width is not carried by the track configuration,
so it is derived from a chunk's byte length and frame count, which holds only
while the track's timescale is its sample rate; that equality is asserted at
run time and checked by a test at four sample rates, because PCM read at the
wrong width is noise that still hashes.

Still missing from the decoders: VP9, AV1, Vorbis and MP2. A file in one of
those is **reported as unreadable, not skipped** — the report says
`INCOMPLETE` and names it. That matters more than it sounds: a deduplicator
that quietly dropped every VP9 in a tree would print a clean list of the rest,
and nothing would tell you a whole codec had been ignored.

⚠ The message is currently misleading, and is reported upstream. A VP9 file
produces

```
decode: invalid sample: NAL unit of 2185855810 bytes with 2939 left
```

which is an H.264 NAL-unit parser being handed VP9 data: the decoder does not
check the codec before parsing, so it reads VP9 bytes as a length prefix and
calls the file **corrupt** instead of saying the codec is unsupported. The
length is bounds-checked, so this is a wrong diagnosis rather than an
unbounded allocation — but it sends you to inspect a file that is fine.

## Test fixtures

Committed so CI runs the real decoders on a machine with no ffmpeg, and their
provenance is written down here rather than remembered.

The audio fixtures are four encodings of one four-second, four-chord melody;
the video fixtures are a two-second clip and **scaled copies of that clip**,
which is what a 4K and a 1080p release of one film are. WAVs are generated
inside the tests, since a WAV is two orders of magnitude larger than its
encoded equivalents and the PCM path is the one place where the bytes on disk
are the thing under test.

```console
ffmpeg -i melody-source.wav -c:a flac -compression_level 12 testdata/melody.flac
ffmpeg -i melody-source.wav -c:a libmp3lame -b:a 96k  testdata/melody.mp3
ffmpeg -i melody-source.wav -c:a libopus   -b:a 64k   testdata/melody.opus
ffmpeg -i melody-source.wav -c:a aac       -b:a 96k   testdata/melody.m4a

ffmpeg -f lavfi -i "testsrc2=size=640x360:rate=15:duration=2" \
  -c:v libx264 -preset veryslow -crf 30 -pix_fmt yuv420p testdata/clip-360p.mp4
ffmpeg -i testdata/clip-360p.mp4 -vf "scale=320:180:flags=lanczos" \
  -c:v libx264 -preset veryslow -crf 30 -pix_fmt yuv420p testdata/clip-180p.mp4
ffmpeg -i testdata/clip-360p.mp4 -vf "scale=160:90:flags=lanczos" \
  -c:v libx264 -preset veryslow -crf 32 -pix_fmt yuv420p testdata/clip-90p.mp4
ffmpeg -f lavfi -i "smptebars=size=640x360:rate=15:duration=2" \
  -c:v libx264 -preset veryslow -crf 30 -pix_fmt yuv420p testdata/clip-other.mp4
ffmpeg -f lavfi -i "testsrc2=size=160x90:rate=15:duration=1" \
  -c:v libvpx-vp9 -b:v 50k -pix_fmt yuv420p testdata/unsupported-vp9.webm
```

⚠ `clip-180p.mp4` is derived from `clip-360p.mp4`, **not** rendered
independently at that size, and that detail is load-bearing. `testsrc2`
rendered independently at 640×360 and 320×180 scores **0.3467**, because the
filter draws its pattern parametrically for the target size — different cell
sizes, different text — so the two clips genuinely hold different pictures.
That looked like a hash defect and was a fixture defect.

## Licence

BSD-3-Clause.
