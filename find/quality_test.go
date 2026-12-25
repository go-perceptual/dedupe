package find

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-avkit/avkit/container"
)

// disc is the same picture at any size, so its resized copies are near
// duplicates of each other.
func disc(side int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			u, v := float64(x)/float64(side), float64(y)/float64(side)
			// Off centre and lopsided: a symmetric picture has many PDQ
			// coefficients at the median, so its bits flip on a re-encode.
			l := 110 + 60*math.Sin(math.Hypot(u-0.31, v-0.67)*23) + 45*math.Sin(u*u*17+v*5) + 30*math.Cos(u*7-v*v*19)
			img.Set(x, y, color.RGBA{uint8(l), uint8(l*0.8 + u*40), uint8(l*0.6 + v*90), 255})
		}
	}
	return img
}

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegBytes(t testing.TB, img image.Image, quality int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// padJPEG appends bytes after the end marker until the file exceeds size bytes,
// so that the WORSE file of a pair is the larger one.
func padJPEG(data []byte, size int) []byte {
	return append(slices.Clone(data), make([]byte, size)...)
}

func put(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(fixtures + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// only runs Find over dir and returns the single group of the list picked.
func only(t *testing.T, dir string, pick func(Result) []Group) Group {
	t.Helper()
	res, err := Find(context.Background(), []string{dir}, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	groups := pick(res)
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1: %+v", len(groups), res)
	}
	return groups[0]
}

func wantKeeper(t *testing.T, g Group, name, code, text string) {
	t.Helper()
	if got := filepath.Base(g.Files[0].Path); got != name {
		t.Errorf("keeper = %s, want %s (%+v)", got, name, g.Reason)
	}
	if g.Reason.Code != code || !strings.Contains(g.Reason.Text, text) {
		t.Errorf("reason = %+v, want code %s with %q", g.Reason, code, text)
	}
}

func near(r Result) []Group { return r.Near }

func TestMorePixelsBeatMoreBytes(t *testing.T) {
	dir := t.TempDir()
	big := jpegBytes(t, disc(640), 60)
	small := padJPEG(jpegBytes(t, disc(320), 90), len(big))
	put(t, dir, "big.jpg", big)
	put(t, dir, "small.jpg", small)
	g := only(t, dir, near)
	if g.Files[1].Size <= g.Files[0].Size {
		t.Fatalf("the smaller picture must have more bytes: %+v", g.Files)
	}
	wantKeeper(t, g, "big.jpg", ReasonPixels, "640x640 vs 320x320")
	if !hasCaveat(g, "another member does better on JPEG quantisation than the kept one") ||
		!hasCaveat(g, upscaleCaveat) {
		t.Errorf("caveats = %q", g.Reason.Caveats)
	}
}

func TestFinerQuantisationBeatsMoreBytes(t *testing.T) {
	dir := t.TempDir()
	fine := jpegBytes(t, disc(320), 92)
	put(t, dir, "fine.jpg", fine)
	put(t, dir, "coarse.jpg", padJPEG(jpegBytes(t, disc(320), 60), len(fine)))
	g := only(t, dir, near)
	wantKeeper(t, g, "fine.jpg", ReasonJPEGQuantisation, "quality 92 vs quality 60")
}

func TestPNGBeatsALargerJPEG(t *testing.T) {
	dir := t.TempDir()
	lossless := pngBytes(t, disc(320))
	put(t, dir, "a.png", lossless)
	put(t, dir, "b.jpg", padJPEG(jpegBytes(t, disc(320), 85), len(lossless)))
	g := only(t, dir, near)
	wantKeeper(t, g, "a.png", ReasonCompression, "lossless png vs lossy jpeg")
}

func TestAnExactGroupIsIdenticalByDefinition(t *testing.T) {
	dir := t.TempDir()
	data := pngBytes(t, disc(64))
	put(t, dir, "b.png", data)
	put(t, dir, "a.png", data)
	g := only(t, dir, func(r Result) []Group { return r.Exact })
	wantKeeper(t, g, "a.png", ReasonIdentical, "identical bytes")
	if g.Files[0].Properties != nil {
		t.Error("an exact group is not measured")
	}
}

// padMP4 appends a "free" box of n bytes: the media in the file is unchanged.
func padMP4(data []byte, n int) []byte {
	free := binary.BigEndian.AppendUint32(nil, uint32(n))
	free = append(append(free, "free"...), make([]byte, n-8)...)
	return append(slices.Clone(data), free...)
}

func TestALosslessRecordingBeatsALargerAAC(t *testing.T) {
	dir := t.TempDir()
	flac := readFixture(t, "melody.flac")
	put(t, dir, "a.flac", flac)
	put(t, dir, "b.m4a", padMP4(readFixture(t, "melody.m4a"), len(flac)))
	g := only(t, dir, func(r Result) []Group { return r.Audio })
	if g.Files[1].Size <= g.Files[0].Size {
		t.Fatalf("the lossy file must be the larger one: %+v", g.Files)
	}
	wantKeeper(t, g, "a.flac", ReasonCompression, "lossless fLaC vs lossy mp4a")
}

func TestAHigherResolutionVideoBeatsALargerFile(t *testing.T) {
	dir := t.TempDir()
	large := readFixture(t, "clip-360p.mp4")
	put(t, dir, "big.mp4", large)
	put(t, dir, "small.mp4", padMP4(readFixture(t, "clip-180p.mp4"), len(large)))
	g := only(t, dir, func(r Result) []Group { return r.Video })
	if g.Files[1].Size <= g.Files[0].Size {
		t.Fatalf("the smaller video must be the larger file: %+v", g.Files)
	}
	wantKeeper(t, g, "big.mp4", ReasonPixels, "640x360 vs 320x180")
}

// ranked ranks hand-made members, named in the order given, and returns the
// group.
func ranked(kind string, sizes []int64, props ...*Properties) Group {
	g := Group{Kind: kind}
	for i, p := range props {
		size := int64(100)
		if sizes != nil {
			size = sizes[i]
		}
		g.Files = append(g.Files, File{Path: string(rune('a' + i)), Size: size, Properties: p})
	}
	var criteria []criterion
	if r := rankers[kind]; r != nil {
		criteria = r(props)
	}
	rank(&g, criteria)
	return g
}

func TestEachCriterionDecidesWhenTheOnesBeforeItTie(t *testing.T) {
	image := func(change func(*Properties)) *Properties {
		p := &Properties{Width: 10, Height: 10, Codec: "png", Compression: "lossless", Color: "color", BitDepth: 8}
		change(p)
		return p
	}
	video := func(change func(*Properties)) *Properties {
		p := &Properties{Width: 10, Height: 10, Duration: 10, Codec: "avc1", Compression: "lossy", Bitrate: 1000, FrameRate: 25}
		change(p)
		return p
	}
	audio := func(change func(*Properties)) *Properties {
		p := &Properties{Duration: 10, Codec: "mp3", Compression: "lossy", Channels: 2, Bitrate: 128000, SampleRate: 44100}
		change(p)
		return p
	}
	pcm := func(change func(*Properties)) *Properties {
		return audio(func(p *Properties) {
			p.Codec, p.Compression, p.BitDepth, p.Bitrate = "ipcm", "lossless", 16, 1411200
			change(p)
		})
	}
	same := func(*Properties) {}
	// In each case the SECOND member is the better one.
	for _, c := range []struct {
		kind, code, text string
		worse, better    *Properties
	}{
		{"near", ReasonColor, "color vs gray", image(func(p *Properties) { p.Color = "gray" }), image(same)},
		{"near", ReasonCompression, "lossless png vs palette gif",
			image(func(p *Properties) { p.Color, p.Codec = "palette", "gif" }), image(same)},
		{"near", ReasonBitDepth, "16-bit vs 8-bit", image(same), image(func(p *Properties) { p.BitDepth = 16 })},
		{"near", ReasonJPEGQuantisation, "table sum 100 vs table sum 200",
			image(func(p *Properties) { p.Codec, p.Compression, p.JPEGQuantSum = "jpeg", "lossy", 200 }),
			image(func(p *Properties) { p.Codec, p.Compression, p.JPEGQuantSum = "jpeg", "lossy", 100 })},
		// An excerpt at a high bitrate does not beat the whole.
		{"video", ReasonDuration, "10.0 s vs 4.0 s", video(func(p *Properties) { p.Duration, p.Bitrate = 4, 9000 }), video(same)},
		// 1000 bit/s of HEVC is ordered above 1400 of AVC.
		{"video", ReasonBitrate, "hvc1 1 kbit/s vs avc1 1 kbit/s",
			video(func(p *Properties) { p.Bitrate = 1400 }), video(func(p *Properties) { p.Codec = "hvc1" })},
		{"video", ReasonFrameRate, "50.00 fps vs 25.00 fps", video(same), video(func(p *Properties) { p.FrameRate = 50 })},
		{"audio", ReasonChannels, "2 channel(s) vs 1 channel(s)", audio(func(p *Properties) { p.Channels = 1 }), audio(same)},
		{"audio", ReasonBitrate, "mp3 128 kbit/s vs mp3 64 kbit/s", audio(func(p *Properties) { p.Bitrate = 64000 }), audio(same)},
		{"audio", ReasonSampleRate, "96000 Hz vs 44100 Hz", pcm(same), pcm(func(p *Properties) { p.SampleRate = 96000 })},
		{"audio", ReasonBitDepth, "24-bit vs 16-bit", pcm(same), pcm(func(p *Properties) { p.BitDepth = 24 })},
		// The efficiency ordering: AAC and Opus stand for more than MP3.
		{"audio", ReasonBitrate, "mp4a 100 kbit/s vs mp3 120 kbit/s",
			audio(func(p *Properties) { p.Bitrate = 120000 }), audio(func(p *Properties) { p.Codec, p.Bitrate = "mp4a", 100000 })},
		{"audio", ReasonBitrate, "Opus 90 kbit/s vs mp3 128 kbit/s",
			audio(same), audio(func(p *Properties) { p.Codec, p.Bitrate = "Opus", 90000 })},
	} {
		g := ranked(c.kind, nil, c.worse, c.better)
		if g.Files[0].Path != "b" || g.Reason.Code != c.code || !strings.Contains(g.Reason.Text, c.text) {
			t.Errorf("%s %s: first %s, reason %+v", c.kind, c.code, g.Files[0].Path, g.Reason)
		}
	}
}

func TestWhatCannotBeReadKeepsTheOrderItHad(t *testing.T) {
	known := &Properties{Width: 10, Height: 10, Codec: "png", Compression: "lossless", Color: "color", BitDepth: 8,
		Frames: 1, Transparency: "none"}
	g := ranked("near", []int64{200, 100}, nil, known)
	// Nothing is proposed: what the unreadable one holds cannot be compared.
	if g.Files[0].Path != "a" || !g.Undecided() || !strings.Contains(g.Reason.Text, "a could not be read") ||
		!hasCaveat(g, "dimensions not compared") {
		t.Errorf("unreadable member: first %s, %+v", g.Files[0].Path, g.Reason)
	}
	// Whichever of the two is larger.
	g = ranked("near", []int64{200, 100}, known, nil)
	if !g.Undecided() || g.Files[0].Path != "a" {
		t.Errorf("unreadable second: first %s, %+v", g.Files[0].Path, g.Reason)
	}
	// Two that cannot be read keep the order they had.
	g = ranked("near", []int64{200, 100}, nil, nil)
	if g.Files[0].Path != "a" || g.Reason.Code != ReasonUnknown || !strings.HasSuffix(g.Reason.Text, "order by size then path") {
		t.Errorf("both unreadable: first %s, %+v", g.Files[0].Path, g.Reason)
	}

	// A codec nothing here knows is not the worst: bitrate is left out for both,
	// and the criterion after it decides.
	av := func(codec string, bitrate int64, fps float64) *Properties {
		return &Properties{Width: 10, Height: 10, Duration: 10, Codec: codec,
			Compression: compressionOf(codec), Bitrate: bitrate, FrameRate: fps}
	}
	g = ranked("video", nil, av("vvc1", 10, 50), av("avc1", 9000, 25))
	if g.Files[0].Path != "a" || g.Reason.Code != ReasonFrameRate ||
		!slices.Contains(g.Reason.Caveats, "bitrate not compared: unknown for some files") {
		t.Errorf("unknown codec: first %s, %+v", g.Files[0].Path, g.Reason)
	}

	// Nor is a kind of group with no criteria reordered.
	g = ranked("document", []int64{200, 100}, known, known)
	if g.Files[0].Path != "a" || g.Reason.Code != ReasonSize {
		t.Errorf("unknown kind: first %s, %+v", g.Files[0].Path, g.Reason)
	}
	g = ranked("near", nil, known, known)
	if g.Files[0].Path != "a" || g.Reason.Code != ReasonPath {
		t.Errorf("all equal: first %s, %+v", g.Files[0].Path, g.Reason)
	}
}

func TestMeasureImageReadsWhatTheHeaderSays(t *testing.T) {
	dir := t.TempDir()
	gray := image.NewGray(image.Rect(0, 0, 8, 8))
	pal := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black, color.RGBA{255, 0, 0, 255}})
	grayPal := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black, color.White})
	var g bytes.Buffer
	if err := gif.Encode(&g, pal, nil); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "gray.png", pngBytes(t, gray))
	put(t, dir, "gray.jpg", jpegBytes(t, gray, 75))
	put(t, dir, "pal.png", pngBytes(t, pal))
	put(t, dir, "graypal.png", pngBytes(t, grayPal))
	put(t, dir, "pal.gif", g.Bytes())
	put(t, dir, "deep.png", pngBytes(t, image.NewRGBA64(image.Rect(0, 0, 8, 8))))
	for _, c := range []struct {
		name, colour, compression string
		depth, quality            int
	}{
		{"gray.png", "gray", "lossless", 8, 0},
		{"gray.jpg", "gray", "lossy", 8, 75},
		{"pal.png", "palette", "lossless", 8, 0},
		{"graypal.png", "gray", "lossless", 8, 0},
		{"pal.gif", "palette", "lossless", 8, 0},
		{"deep.png", "color", "lossless", 16, 0},
	} {
		p := measureImage(filepath.Join(dir, c.name))
		if p == nil || p.Width != 8 || p.Color != c.colour || p.Compression != c.compression ||
			p.BitDepth != c.depth || p.JPEGQuality != c.quality {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
	put(t, dir, "junk.png", []byte("not a picture"))
	for _, n := range []string{"junk.png", "absent.png"} {
		if p := measureImage(filepath.Join(dir, n)); p != nil {
			t.Errorf("%s: %+v, want unknown", n, p)
		}
		if p := measureTrack(filepath.Join(dir, n), nil); p != nil {
			t.Errorf("track of %s: %+v, want unknown", n, p)
		}
	}
	if colorOf(color.AlphaModel) != "" || paletteColor(nil) != "palette" {
		t.Error("an unknown colour model is not named, an empty palette is not grey")
	}
	var p Properties
	pngProperties(strings.NewReader("short"), &p)
	if p.BitDepth != 0 {
		t.Errorf("short PNG: %+v", p)
	}
}

func TestMeasureTracksOfTheFixtures(t *testing.T) {
	v := measurers[KindVideo](fixtures + "clip-360p.mp4")
	if v == nil || v.Width != 640 || v.Height != 360 || v.Codec != "avc1" || v.Bitrate == 0 || math.Round(v.FrameRate) != 15 {
		t.Errorf("clip-360p: %+v", v)
	}
	a := measurers[KindAudio](fixtures + "melody.flac")
	if a == nil || a.BitDepth != 16 || a.SampleRate != 44100 || a.Channels != 2 || a.Compression != "lossless" {
		t.Errorf("melody.flac: %+v", a)
	}
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "a.wav"), melody(fourChords(), 8000), 8000)
	w := measurers[KindAudio](filepath.Join(dir, "a.wav"))
	if w == nil || w.BitDepth != 16 || w.SampleRate != 8000 || w.Bitrate != 256000 {
		t.Errorf("wav: %+v", w)
	}
	// An audio file has no video track.
	if p := measurers[KindVideo](fixtures + "melody.flac"); p != nil {
		t.Errorf("video track of a FLAC: %+v", p)
	}

	var alac Properties
	measureSamples(&alac, container.TrackConfig{Codec: "alac", CodecConfig: []byte{0, 0, 16, 0, 0, 24}}, nil)
	if alac.BitDepth != 24 || alac.Duration != 0 || compressionOf("vvc1") != "" {
		t.Errorf("alac: %+v", alac)
	}
	if flacBitDepth([]byte("fLaC")) != 0 {
		t.Error("a truncated STREAMINFO has no bit depth")
	}
}

func FuzzReadJPEGInfo(f *testing.F) {
	f.Add(jpegBytes(f, disc(16), 75))
	f.Add([]byte{0xff, 0xd8, 0xff, 0xdb, 0, 3, 0x10})
	f.Add([]byte{0xff, 0xd8, 0xff, 0xc0, 0, 2, 0xff, 0xda})
	f.Fuzz(func(t *testing.T, data []byte) {
		j, err := readJPEGInfo(bytes.NewReader(data))
		if err != nil {
			return
		}
		if q := j.ijgQuality(); q < 0 || q > 100 || j.quantSum() > 64*math.MaxUint16 {
			t.Fatalf("quality %d, sum %d", q, j.quantSum())
		}
	})
}

func TestReadJPEGInfoReadsTheQualityItWasWrittenWith(t *testing.T) {
	for _, q := range []int{1, 30, 50, 75, 95, 100} {
		j, err := readJPEGInfo(bytes.NewReader(jpegBytes(t, disc(16), q)))
		if err != nil || j.ijgQuality() != q || j.precision != 8 {
			t.Errorf("q%d: got %d, %v", q, j.ijgQuality(), err)
		}
	}
	// A 16-bit table, a restart marker and a fill byte before the scan.
	data := []byte{0xff, 0xd8, 0xff, 0xd0, 0xff, 0xff, 0xdb, 0, 131, 0x10}
	for range 64 {
		data = append(data, 1, 0)
	}
	data = append(data, 0xff, 0xc1, 0, 11, 12, 0, 1, 0, 1, 1, 1, 0x11, 0, 0xff, 0xd9)
	j, err := readJPEGInfo(bytes.NewReader(data))
	if err != nil || j.precision != 12 || j.quantSum() != 64*256 || j.ijgQuality() != 0 {
		t.Errorf("16-bit table: %+v, %v", j, err)
	}
}

func TestReadJPEGInfoRefusesABadHeader(t *testing.T) {
	segments := []byte{0xff, 0xd8}
	for range maxJPEGSegments + 1 {
		segments = append(segments, 0xff, 0x01)
	}
	for name, data := range map[string][]byte{
		"empty":             nil,
		"no SOI":            {0, 0},
		"no marker":         {0xff, 0xd8, 0},
		"fill to the end":   {0xff, 0xd8, 0xff, 0xff},
		"endless fill":      append([]byte{0xff, 0xd8}, bytes.Repeat([]byte{0xff}, maxJPEGFill+10)...),
		"no table":          {0xff, 0xd8, 0xff, 0xda},
		"no length":         {0xff, 0xd8, 0xff, 0xe0, 0},
		"length under two":  {0xff, 0xd8, 0xff, 0xe0, 0, 1},
		"short skip":        {0xff, 0xd8, 0xff, 0xe0, 0, 9},
		"short table":       {0xff, 0xd8, 0xff, 0xdb, 0, 9},
		"truncated table":   {0xff, 0xd8, 0xff, 0xdb, 0, 3, 0},
		"short frame":       {0xff, 0xd8, 0xff, 0xc0, 0, 2},
		"too many segments": segments,
	} {
		if _, err := readJPEGInfo(bytes.NewReader(data)); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}
