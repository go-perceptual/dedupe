package find

// Each refusal of the header reader and of the measurers, asserted on an input
// that WOULD be accepted without it: the file after the fault is well formed.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-avkit/avkit/container"
	"github.com/go-avkit/decode"
)

var (
	soi = []byte{0xff, 0xd8}
	// an 8-bit table 0, all ones
	dqt = append([]byte{0xff, 0xdb, 0, 67, 0}, bytes.Repeat([]byte{1}, 64)...)
	// a frame of one component using table 0, and the start of its scan
	sof = []byte{0xff, 0xc0, 0, 11, 8, 0, 1, 0, 1, 1, 1, 0x11, 0}
	sos = []byte{0xff, 0xda}
)

func join(parts ...[]byte) []byte { return slices.Concat(parts...) }

// flaky delivers its chunks with one read error between each two, and then
// goes on: what is after the error is readable.
type flaky struct {
	chunks [][]byte
	failed bool
}

func (f *flaky) Read(p []byte) (int, error) {
	if len(f.chunks) == 0 {
		return 0, io.EOF
	}
	if f.failed {
		f.failed = false
		return 0, errors.New("transient read error")
	}
	n := copy(p, f.chunks[0])
	if f.chunks[0] = f.chunks[0][n:]; len(f.chunks[0]) == 0 {
		f.chunks, f.failed = f.chunks[1:], true
	}
	return n, nil
}

// refused asserts that r is not read, and turns a crash into a failure.
func refused(t *testing.T, name string, r io.Reader) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("%s: panic: %v", name, p)
		}
	}()
	if j, err := readJPEGInfo(r); err == nil {
		t.Errorf("%s: read as %+v", name, j)
	}
}

func TestEveryJPEGRefusalHolds(t *testing.T) {
	whole := join(soi, dqt, sof, sos)
	if _, err := readJPEGInfo(bytes.NewReader(whole)); err != nil {
		t.Fatalf("the control is not read: %v", err)
	}

	// 16 entries of 3 bytes: a precision that does not exist.
	wide := append([]byte{0xff, 0xdb, 0, 195, 0x20}, make([]byte, 192)...)
	for name, data := range map[string][]byte{
		"not a JPEG start":       join([]byte{0, 0}, dqt, sof, sos),
		"junk between segments":  join(soi, []byte{0}, dqt[1:], sof, sos),
		"endless fill":           join(soi, bytes.Repeat([]byte{0xff}, maxJPEGFill+10), dqt[1:], sof, sos),
		"frame without a table":  join(soi, sof, sos),
		"frame names another":    join(soi, dqt, []byte{0xff, 0xc0, 0, 11, 8, 0, 1, 0, 1, 1, 1, 0x11, 2}, sos),
		"frame names no table":   join(soi, dqt, []byte{0xff, 0xc0, 0, 11, 8, 0, 1, 0, 1, 1, 1, 0x11, 9}, sof, sos),
		"short frame":            join(soi, dqt, []byte{0xff, 0xc0, 0, 4, 8, 0}, sof, sos),
		"table precision":        join(soi, wide, dqt, sof, sos),
		"table number":           join(soi, []byte{0xff, 0xdb, 0, 67, 7}, make([]byte, 64), dqt, sof, sos),
		"truncated table":        join(soi, []byte{0xff, 0xdb, 0, 3, 0}, sof, sos),
		"table length under two": join(soi, []byte{0xff, 0xdb, 0, 1}, dqt, sof, sos),
	} {
		refused(t, name, bytes.NewReader(data))
	}

	app := []byte{0xff, 0xe0, 1, 0} // a segment of 254 bytes
	rest := join(dqt, sof, sos)
	for name, r := range map[string]*flaky{
		// The length is cut after its first byte, which alone reads as 254.
		"error in a length": {chunks: [][]byte{join(soi, app[:3]), join(make([]byte, 254), rest)}},
		"error in a skip":   {chunks: [][]byte{join(soi, app, make([]byte, 10)), rest}},
		"error in a table":  {chunks: [][]byte{join(soi, dqt[:20]), join(sof, sos)}},
	} {
		refused(t, name, r)
	}
}

func TestAPNGHeaderCutShortSetsNothing(t *testing.T) {
	head := make([]byte, 25) // one byte short of the colour type
	head[24] = 8
	p := Properties{Color: "color"}
	pngProperties(bytes.NewReader(head), &p)
	if p.BitDepth != 0 || p.Color != "color" {
		t.Errorf("read from a short header: %+v", p)
	}
}

func TestAnAbsentImageCostsNoMoreThanTheOpen(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.png")
	open := testing.AllocsPerRun(50, func() {
		if f, err := os.Open(absent); err == nil {
			f.Close()
		}
	})
	got := testing.AllocsPerRun(50, func() { measureImage(absent) })
	if got > open {
		t.Errorf("measureImage of an absent file: %v allocations, the open alone %v", got, open)
	}
}

func TestATrackThatCannotBeReadIsUnknown(t *testing.T) {
	junk := filepath.Join(t.TempDir(), "junk")
	if err := os.WriteFile(junk, []byte("not media"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := measureTrack(junk, func(*container.Reader) (uint32, error) {
		t.Error("a track was looked for in a file that did not open")
		return 0, errors.New("unreachable")
	}); p != nil {
		t.Errorf("junk: %+v", p)
	}

	video := fixtures + "clip-360p.mp4"
	if p := measureTrack(video, func(r *container.Reader) (uint32, error) {
		id, err := decode.FirstVideoTrack(r)
		if err != nil {
			t.Fatal(err)
		}
		return id, errors.New("refused")
	}); p != nil {
		t.Errorf("a track refused by the caller: %+v", p)
	}
	if p := measureTrack(video, func(*container.Reader) (uint32, error) { return 999, nil }); p != nil {
		t.Errorf("a track with no configuration: %+v", p)
	}
}

// The m4a fixture relabelled as ALAC, whose configuration says 24 bits, then
// with a sample-to-chunk table that names a chunk which does not exist.
func TestATrackWithoutSamplesGivesNothingFromThem(t *testing.T) {
	data := bytes.Replace(readFixture(t, "melody.m4a"), []byte("mp4a"), []byte("alac"), 1)
	data = bytes.Replace(data, []byte("esds"), []byte("alac"), 1)
	config := bytes.Index(data, []byte{0x03, 0x80, 0x80, 0x80})
	stsc := bytes.Index(data, []byte("stsc"))
	if config < 0 || stsc < 0 {
		t.Fatal("the fixture changed")
	}
	data[config+5] = 24
	dir := t.TempDir()
	measure := func() *Properties {
		path := filepath.Join(dir, "a.m4a")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return measureTrack(path, decode.FirstAudioTrack)
	}
	if p := measure(); p == nil || p.BitDepth != 24 || p.Duration == 0 {
		t.Fatalf("control: %+v", p)
	}
	copy(data[stsc+12:], bytes.Repeat([]byte{0xff}, 8))
	if p := measure(); p == nil || p.Codec != "alac" || p.BitDepth != 0 || p.Duration != 0 {
		t.Errorf("unreadable samples: %+v", p)
	}
}

func TestAStreamInfoOfAnotherBlockHasNoBitDepth(t *testing.T) {
	block := make([]byte, 4+34)
	block[4+12] = 0x01 // would read as 17 bits
	if got := flacBitDepth(block); got != 17 {
		t.Fatalf("control: %d", got)
	}
	block[0] = 4 // a VORBIS_COMMENT block
	if got := flacBitDepth(block); got != 0 {
		t.Errorf("another block read as %d bits", got)
	}
}

func TestLosslessAndLossyRecordingsHaveNoMissingCriterion(t *testing.T) {
	for _, p := range []Properties{
		// A lossy recording has no bit depth, a lossless one is not ranked by
		// its bitrate: neither is something that could not be read.
		{Duration: 10, Codec: "mp3", Compression: "lossy", Channels: 2, Bitrate: 128000, SampleRate: 44100},
		{Duration: 10, Codec: "fLaC", Compression: "lossless", Channels: 2, Bitrate: 700000, SampleRate: 44100, BitDepth: 16},
	} {
		a, b := p, p
		if g := ranked("audio", nil, &a, &b); g.Reason.Code != ReasonPath {
			t.Errorf("%s: %+v", p.Codec, g.Reason)
		}
	}
}

func TestOnlyTheSameCodecIsSaidToBeLessCompressed(t *testing.T) {
	large := &Properties{Width: 20, Height: 20, Duration: 10, Codec: "avc1", Bitrate: 1000}
	small := &Properties{Width: 10, Height: 10, Duration: 10, Codec: "hvc1", Bitrate: 9000}
	g := ranked("video", nil, large, small)
	if g.Reason.Code != ReasonPixels || slices.Contains(g.Reason.Caveats, "another member is compressed less than the kept one") {
		t.Errorf("two codecs: %+v", g.Reason)
	}
}

func TestAMemberWithoutPropertiesMakesEveryCriterionUnknown(t *testing.T) {
	g := Group{Files: []File{{Path: "a"}, {Path: "b"}}}
	// A criterion that would answer even for a member nothing was read from.
	rank(&g, []criterion{{name: "any", value: func(*Properties) (float64, bool) { return 1, true }}})
	if g.Reason.Code != ReasonUnknown {
		t.Errorf("reason = %+v", g.Reason)
	}
}
