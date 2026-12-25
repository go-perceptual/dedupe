// Cases where the largest file is the right one, or where the winner of one
// criterion loses on another.

package find

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-avkit/avkit/container"
)

func hasCaveat(g Group, part string) bool {
	return slices.ContainsFunc(g.Reason.Caveats, func(c string) bool { return strings.Contains(c, part) })
}

// poster is disc in 16 colours, indexed, and the same pixels as RGBA.
func poster(side int) (*image.Paletted, *image.RGBA) {
	src := disc(side)
	pal := make(color.Palette, 16)
	for i := range pal {
		v := uint8(i * 17)
		pal[i] = color.RGBA{v, v / 5 * 4, v / 5 * 3, 255}
	}
	p := image.NewPaletted(src.Bounds(), pal)
	flat := image.NewRGBA(src.Bounds())
	for y := range side {
		for x := range side {
			r, _, _, _ := src.At(x, y).RGBA()
			p.SetColorIndex(x, y, uint8(r>>12))
			flat.Set(x, y, pal[r>>12])
		}
	}
	return p, flat
}

func grey(side, depth int) image.Image {
	src := disc(side)
	if depth == 16 {
		m := image.NewGray16(src.Bounds())
		for y := range side {
			for x := range side {
				m.Set(x, y, src.At(x, y))
			}
		}
		return m
	}
	m := image.NewGray(src.Bounds())
	for y := range side {
		for x := range side {
			m.Set(x, y, src.At(x, y))
		}
	}
	return m
}

func keeperOfPair(t *testing.T, first string, a []byte, second string, b []byte) Group {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, first, a)
	put(t, dir, second, b)
	return only(t, dir, near)
}

// Neither an indexed file nor a lossy one is proven better: size decides, both
// ways, and the group says so.
func TestIndexedAndLossyAreNotRankedOnCompression(t *testing.T) {
	indexed, flat := poster(320)
	original := pngBytes(t, indexed)
	lossy := jpegBytes(t, flat, 30)
	for _, c := range []struct {
		name   string
		a, b   []byte
		keeper string
	}{
		{"indexed larger", padJPEG(original, len(lossy)), lossy, "a.png"},
		{"lossy larger", original, padJPEG(lossy, len(original)), "b.jpg"},
	} {
		g := keeperOfPair(t, "a.png", c.a, "b.jpg", c.b)
		wantKeeper(t, g, c.keeper, ReasonSize, "larger file")
		if !hasCaveat(g, paletteCaveat) {
			t.Errorf("%s: caveats = %q", c.name, g.Reason.Caveats)
		}
	}
}

// A truecolour lossless file still ranks above both.
func TestTruecolourLosslessBeatsIndexedAndLossy(t *testing.T) {
	indexed, flat := poster(320)
	dir := t.TempDir()
	truecolour := pngBytes(t, flat)
	put(t, dir, "a.png", pngBytes(t, indexed))
	put(t, dir, "b.png", truecolour)
	put(t, dir, "c.jpg", padJPEG(jpegBytes(t, flat, 90), len(truecolour)))
	wantKeeper(t, only(t, dir, near), "b.png", ReasonCompression, "lossless png")
}

// In such a group a coarse JPEG stays behind the fine one, whatever its size.
func TestIndexedDoesNotHideTheQuantisationOfJPEGs(t *testing.T) {
	sized := func(codec, compression, colour string, sum int) *Properties {
		return &Properties{Width: 10, Height: 10, Codec: codec, Compression: compression, Color: colour,
			BitDepth: 8, JPEGQuantSum: sum, Frames: 1, Transparency: "none"}
	}
	g := ranked("near", []int64{100, 900, 100},
		sized("gif", "lossless", "palette", 0), sized("jpeg", "lossy", "color", 900), sized("jpeg", "lossy", "color", 100))
	order := g.Files[0].Path + g.Files[1].Path + g.Files[2].Path
	if order != "acb" {
		t.Errorf("order %s, want acb (%+v)", order, g.Reason)
	}
	g = ranked("near", []int64{100, 900}, sized("gif", "lossless", "palette", 0), sized("webp", "lossy", "color", 0))
	if g.Reason.Code != ReasonUnknown || !hasCaveat(g, "JPEG quantisation not compared") {
		t.Errorf("no JPEG: first %s, %+v", g.Files[0].Path, g.Reason)
	}
}

func TestATransparentPictureBeatsItsFlattenedCopy(t *testing.T) {
	indexed, flat := poster(320)
	clear := *indexed
	clear.Palette = slices.Clone(indexed.Palette)
	clear.Palette[0] = color.NRGBA{}
	lossy := jpegBytes(t, flat, 30)
	original := pngBytes(t, &clear)
	g := keeperOfPair(t, "a.png", original, "b.jpg", padJPEG(lossy, len(original)))
	wantKeeper(t, g, "a.png", ReasonTransparency, "transparent pixels vs none")
}

func TestAnAnimationBeatsAStill(t *testing.T) {
	indexed, flat := poster(320)
	anim := &gif.GIF{}
	for i := range 10 {
		frame := *indexed
		frame.Pix = slices.Clone(indexed.Pix)
		if i > 0 {
			copy(frame.Pix[i*3200:], make([]byte, 3200))
		}
		anim.Image = append(anim.Image, &frame)
		anim.Delay = append(anim.Delay, 10)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, anim); err != nil {
		t.Fatal(err)
	}
	still := padJPEG(jpegBytes(t, flat, 30), b.Len())
	g := keeperOfPair(t, "a.gif", b.Bytes(), "b.jpg", still)
	wantKeeper(t, g, "a.gif", ReasonAnimation, "10 frames vs 1")
}

// A grey picture stored in colour is not a colour picture: the grey original,
// stored without loss, is kept.
func TestAGreyOriginalBeatsAColourJPEGOfIt(t *testing.T) {
	original := pngBytes(t, grey(320, 16))
	rgb := image.NewRGBA(image.Rect(0, 0, 320, 320))
	m := grey(320, 8).(*image.Gray)
	for y := range 320 {
		for x := range 320 {
			rgb.Set(x, y, m.At(x, y))
		}
	}
	lossy := jpegBytes(t, rgb, 20)
	g := keeperOfPair(t, "a.png", original, "b.jpg", padJPEG(lossy, len(original)))
	wantKeeper(t, g, "a.png", ReasonCompression, "lossless png vs lossy jpeg")
	if got := g.Files[1].Properties; got.Color != "color" || got.ColorContent != "gray" {
		t.Errorf("b.jpg: %+v", got)
	}
}

func TestAColourPhotoBeatsAGreyCopyOfIt(t *testing.T) {
	photo := jpegBytes(t, disc(320), 85)
	copied := jpegBytes(t, grey(320, 8), 85)
	g := keeperOfPair(t, "a.jpg", photo, "b.jpg", padJPEG(copied, len(photo)+1000))
	wantKeeper(t, g, "a.jpg", ReasonColor, "color vs gray")
	// A lossless grey copy points the other way.
	g = keeperOfPair(t, "a.jpg", photo, "b.png", pngBytes(t, grey(320, 8)))
	wantUndecided(t, g, "color vs gray", "lossless png vs lossy jpeg")
}

// One pixel row more is the same size.
func TestOnePixelMoreDoesNotBeatLossless(t *testing.T) {
	original := pngBytes(t, disc(640))
	g := keeperOfPair(t, "a.png", original, "b.jpg", padJPEG(jpegBytes(t, disc(641), 5), len(original)))
	wantKeeper(t, g, "a.png", ReasonCompression, "lossless png vs lossy jpeg")
}

// A picture that wins on pixels says what it loses on, across codecs.
func TestTheWinnerSaysWhereAnotherMemberDoesBetter(t *testing.T) {
	original := pngBytes(t, disc(320))
	g := keeperOfPair(t, "a.png", original, "b.jpg", jpegBytes(t, disc(640), 20))
	wantKeeper(t, g, "b.jpg", ReasonPixels, "640x640 vs 320x320")
	if !hasCaveat(g, "does better on compression than the kept one: lossless png vs lossy jpeg") {
		t.Errorf("caveats = %q", g.Reason.Caveats)
	}
}

func TestAnUnreadableMemberIsAlwaysReported(t *testing.T) {
	p := func(side int) *Properties {
		return &Properties{Width: side, Height: side, Codec: "png", Compression: "lossless", Color: "color", BitDepth: 8}
	}
	for _, g := range []Group{ranked("near", nil, p(20), p(10), nil), ranked("near", nil, p(10), p(20), nil)} {
		if !hasCaveat(g, "dimensions not compared: unknown for some files") {
			t.Errorf("%+v", g.Reason)
		}
	}
	// The criterion that decides comes before the one that cannot be compared.
	q, r := p(20), p(10)
	q.BitDepth, r.BitDepth = 0, 8
	if g := ranked("near", nil, r, q); g.Reason.Code != ReasonPixels || !hasCaveat(g, "bit depth not compared") {
		t.Errorf("%+v", g.Reason)
	}
}

func TestFewerChannelsOrALowerRateLoseBeforeCompression(t *testing.T) {
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "a.wav"), melody(fourChords(), 8000), 8000)
	wav, err := os.ReadFile(filepath.Join(dir, "a.wav"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "b.mp3", readFixture(t, "melody.mp3"))
	g := only(t, dir, func(r Result) []Group { return r.Audio })
	if filepath.Base(g.Files[0].Path) != "b.mp3" || (g.Reason.Code != ReasonChannels && g.Reason.Code != ReasonSampleRate) ||
		!hasCaveat(g, "does better on compression") || len(wav) == 0 {
		t.Errorf("first %s, %+v", g.Files[0].Path, g.Reason)
	}

	a := func(codec, compression string, channels, rate int) *Properties {
		return &Properties{Duration: 10, Codec: codec, Compression: compression, Channels: channels,
			SampleRate: rate, Bitrate: 128000, BitDepth: 16}
	}
	// 8 kHz lossless against 44.1 kHz lossy.
	g = ranked("audio", []int64{900, 100}, a("ipcm", "lossless", 2, 8000), a("mp3", "lossy", 2, 44100))
	if g.Files[0].Path != "b" || g.Reason.Code != ReasonSampleRate {
		t.Errorf("rate: first %s, %+v", g.Files[0].Path, g.Reason)
	}
	// Above 44.1 kHz, lossless comes first.
	g = ranked("audio", nil, a("mp3", "lossy", 2, 48000), a("fLaC", "lossless", 2, 44100))
	if g.Files[0].Path != "b" || g.Reason.Code != ReasonCompression || !hasCaveat(g, "sample rate above 44.1 kHz") {
		t.Errorf("above: first %s, %+v", g.Files[0].Path, g.Reason)
	}
}

// longer multiplies the decoding durations an MP4 declares.
func longer(t *testing.T, mp4 []byte, k uint32) []byte {
	t.Helper()
	b := slices.Clone(mp4)
	i := bytes.Index(b, []byte("stts"))
	if i < 0 {
		t.Fatal("no stts box")
	}
	entries := binary.BigEndian.Uint32(b[i+8:])
	for e := range entries {
		at := i + 12 + 8*int(e) + 4
		binary.BigEndian.PutUint32(b[at:], binary.BigEndian.Uint32(b[at:])*k)
	}
	return b
}

func TestADeclaredDurationIsReportedAsDeclared(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.mp4", readFixture(t, "clip-360p.mp4"))
	put(t, dir, "b.mp4", longer(t, readFixture(t, "clip-180p.mp4"), 2))
	g := only(t, dir, func(r Result) []Group { return r.Video })
	wantKeeper(t, g, "b.mp4", ReasonDuration, "s vs")
	if !hasCaveat(g, "declares") || !hasCaveat(g, "does better on dimensions than the kept one") {
		t.Errorf("caveats = %q", g.Reason.Caveats)
	}
}

// withSound muxes the video of one fixture with the sound of another.
func withSound(t *testing.T, video, audio string) []byte {
	t.Helper()
	var out bytes.Buffer
	m := container.NewProgressiveMuxer(&out)
	var ids []uint32
	var tracks [][]container.Sample
	for _, src := range []struct {
		name string
		kind container.Kind
	}{{video, container.Video}, {audio, container.Audio}} {
		r, closeFile, err := container.OpenFile(fixtures + src.name)
		if err != nil {
			t.Fatal(err)
		}
		defer closeFile()
		for _, tr := range r.File().Tracks {
			if tr.Kind != src.kind {
				continue
			}
			cfg, err := r.TrackConfig(tr.ID)
			if err != nil {
				t.Fatal(err)
			}
			id, err := m.AddTrack(cfg)
			if err != nil {
				t.Fatal(err)
			}
			samples, err := r.Samples(tr.ID)
			if err != nil {
				t.Fatal(err)
			}
			ids, tracks = append(ids, id), append(tracks, samples)
		}
	}
	for i, samples := range tracks {
		for _, s := range samples {
			if err := m.WriteSample(ids[i], s); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := m.Close(); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestAVideoWithSoundBeatsASilentOneOfHigherBitrate(t *testing.T) {
	dir := t.TempDir()
	sound := withSound(t, "clip-360p.mp4", "melody.m4a")
	put(t, dir, "a.mp4", sound)
	put(t, dir, "b.mp4", padMP4(readFixture(t, "clip-360p.mp4"), len(sound)))
	g := only(t, dir, func(r Result) []Group { return r.Video })
	wantKeeper(t, g, "a.mp4", ReasonSound, "a sound track vs none")

	v := func(sound string, rate int64) *Properties {
		return &Properties{Width: 10, Height: 10, Duration: 10, Codec: "avc1", Compression: "lossy",
			Bitrate: rate, FrameRate: 25, Sound: sound}
	}
	g = ranked("video", nil, v("none", 527000), v("yes", 450000))
	if g.Files[0].Path != "b" || g.Reason.Code != ReasonSound || !hasCaveat(g, "does better on bitrate") {
		t.Errorf("first %s, %+v", g.Files[0].Path, g.Reason)
	}
}

func TestTheDurationToleranceIsTwoPercentAndAtMostTwoSeconds(t *testing.T) {
	v := func(seconds float64) *Properties {
		return &Properties{Width: 10, Height: 10, Duration: seconds, Codec: "avc1", Compression: "lossy",
			Bitrate: 1000, FrameRate: 25}
	}
	for _, c := range []struct {
		long, short float64
		full        bool
	}{
		{10, 9.6, true}, {10, 9.4, false},
		{60, 58.9, true}, {60, 58.5, false},
		{7200, 7198.5, true}, {7200, 7197, false}, {7200, 7056, false},
	} {
		// The shorter one has the higher bitrate: it wins only when full length.
		short := v(c.short)
		short.Bitrate = 2000
		g := ranked("video", nil, v(c.long), short)
		if full := g.Files[0].Path == "b"; full != c.full {
			t.Errorf("%v of %v: full %v, want %v (%+v)", c.short, c.long, full, c.full, g.Reason)
		}
	}
}

// Ranking a group moves bytes between "kept" and "recoverable", so the groups
// are sorted again.
func TestGroupsAreOrderedByWhatTheirNewKeeperFrees(t *testing.T) {
	dir := t.TempDir()
	big := jpegBytes(t, disc(640), 60)
	small := padJPEG(jpegBytes(t, disc(320), 90), 400000)
	put(t, dir, "a-big.jpg", big)
	put(t, dir, "a-small.jpg", small)
	stripes := image.NewGray(image.Rect(0, 0, 320, 320))
	for y := range 320 {
		for x := range 320 {
			stripes.Pix[y*320+x] = uint8(128 + 90*math.Sin(float64(x)/11)*math.Cos(float64(y*x)/4000))
		}
	}
	other := jpegBytes(t, stripes, 80)
	put(t, dir, "b-1.jpg", padJPEG(other, 200000))
	put(t, dir, "b-2.jpg", padJPEG(other, 100000))
	res, err := Find(t.Context(), []string{dir}, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Near) != 2 {
		t.Fatalf("got %d groups: %+v", len(res.Near), res.Near)
	}
	if got := filepath.Base(res.Near[0].Files[0].Path); got != "a-big.jpg" {
		t.Errorf("first group keeps %s, want a-big.jpg", got)
	}
}

// Whatever the order the members arrive in, the first one ties on every
// criterion usable for the group.
func TestRankingDoesNotDependOnTheOrderOfMembers(t *testing.T) {
	r := rand.New(rand.NewSource(8))
	pick := func(s ...string) string { return s[r.Intn(len(s))] }
	for range 3000 {
		var ps []*Properties
		for range 2 + r.Intn(4) {
			ps = append(ps, &Properties{
				Width: 100 + r.Intn(3), Height: 100, Codec: pick("png", "jpeg", "gif"),
				Compression: pick("lossless", "lossy"), Color: pick("color", "gray", "palette"),
				BitDepth: 8 * (1 + r.Intn(2)), JPEGQuantSum: 100 * r.Intn(3), Frames: r.Intn(3),
				Transparency: pick("", "none", "used"),
			})
		}
		keys := func(g Group) (out []float64) {
			members := []*Properties{}
			for _, f := range g.Files {
				members = append(members, f.Properties)
			}
			for _, c := range imageCriteria(members) {
				usable := true
				for _, p := range members {
					_, known := c.value(p)
					usable = usable && known
				}
				if usable {
					v, _ := c.value(g.Files[0].Properties)
					out = append(out, v)
				}
			}
			return out
		}
		want := keys(ranked("near", nil, ps...))
		r.Shuffle(len(ps), func(i, j int) { ps[i], ps[j] = ps[j], ps[i] })
		if got := keys(ranked("near", nil, ps...)); !slices.Equal(got, want) {
			t.Fatalf("%v then %v", want, got)
		}
	}
}

// withChunk inserts a chunk after a PNG's header.
func withChunk(data []byte, kind string, body []byte) []byte {
	return slices.Concat(data[:33], pngChunk(kind, body), data[33:])
}

func pngChunk(kind string, body []byte) []byte {
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	chunk = append(append(chunk, kind...), body...)
	return binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
}

// apng makes a PNG declare an animation of declared frames and hold held of
// them, the first being its own picture.
func apng(data []byte, declared, held int) []byte {
	control := make([]byte, 26)
	body := data[:len(data)-12] // without IEND
	for range held - 1 {
		body = slices.Concat(body, pngChunk("fcTL", control), pngChunk("fdAT", make([]byte, 8)))
	}
	count := binary.BigEndian.AppendUint32(nil, uint32(declared))
	return slices.Concat(body[:33], pngChunk("acTL", append(count, 0, 0, 0, 0)), pngChunk("fcTL", control),
		body[33:], data[len(data)-12:])
}

func TestMeasureImageReadsFramesAndTransparency(t *testing.T) {
	dir := t.TempDir()
	opaque := pngBytes(t, disc(8))
	put(t, dir, "still.png", opaque)
	put(t, dir, "apng.png", apng(opaque, 3, 3))
	put(t, dir, "opaque-alpha.png", withChunk(opaque, "tRNS", []byte{0, 1, 0, 1, 0, 1}))
	put(t, dir, "cut.png", opaque[:40])
	for _, c := range []struct {
		name, transparency string
		frames             int
		ask                bool
	}{
		{"still.png", "none", 1, false},
		{"apng.png", "none", 3, false},
		{"opaque-alpha.png", "", 1, true},
		{"cut.png", "", 0, false},
	} {
		p := measureImage(filepath.Join(dir, c.name))
		if p == nil || p.Transparency != c.transparency || p.Frames != c.frames || p.mayBeTransparent != c.ask {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
}

func TestInspectPixelsRefusesWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	whole := pngBytes(t, disc(64))
	put(t, dir, "whole.png", whole)
	put(t, dir, "cut.png", whole[:len(whole)/2])
	put(t, dir, "junk.png", []byte("not a picture"))
	for _, n := range []string{"cut.png", "junk.png", "absent.png"} {
		if a, c, err := inspectPixels(filepath.Join(dir, n)); a != "" || c != "" || err == nil {
			t.Errorf("%s: %q %q %v", n, a, c, err)
		}
	}
	old := maxInspectPixels
	maxInspectPixels = 64*64 - 1
	a, c, err := inspectPixels(filepath.Join(dir, "whole.png"))
	maxInspectPixels = old
	if a != "" || c != "" || !errors.Is(err, errPictureSize) {
		t.Errorf("too large: %q %q %v", a, c, err)
	}
	if a, c, err := inspectPixels(filepath.Join(dir, "whole.png")); a != "none" || c != "color" || err != nil {
		t.Errorf("whole: %q %q %v", a, c, err)
	}
	if a, c := pixelsOf(struct{ image.Image }{disc(4)}); a != "" || c != "" {
		t.Errorf("no RGBA64At: %q %q", a, c)
	}
	// A picture declared grey or colour whose pixels cannot be read has no
	// known colour.
	grp := []Group{{Files: []File{
		{Path: filepath.Join(dir, "cut.png")}, {Path: filepath.Join(dir, "other.png")},
	}}}
	props := map[string]*Properties{
		grp[0].Files[0].Path: {Color: "color"},
		grp[0].Files[1].Path: {Color: "gray"},
	}
	inspectAll(t.Context(), grp, props, 1)
	if p := props[grp[0].Files[0].Path]; colourOf(p) != "" {
		t.Errorf("unreadable: %+v", p)
	}
}

func gifSeed(t testing.TB) []byte {
	t.Helper()
	pal := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.NRGBA{}, color.Black})
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{pal, pal}, Delay: []int{1, 1}, LoopCount: 2}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestGIFInfoCountsFramesAndRefusesDamage(t *testing.T) {
	data := gifSeed(t)
	frames, transparent, err := gifInfo(bytes.NewReader(data))
	if err != nil || frames != 2 || !transparent {
		t.Errorf("seed: %d %v %v", frames, transparent, err)
	}
	// Cut anywhere, it is refused.
	for n := range len(data) {
		if _, _, err := gifInfo(bytes.NewReader(data[:n])); err == nil {
			t.Errorf("cut at %d: read", n)
		}
	}
	head := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00")
	for name, tail := range map[string]string{
		"unknown block":       "\x99",
		"no label":            "\x21",
		"short control":       "\x21\xf9\x04",
		"short descriptor":    "\x2c\x00",
		"short local table":   "\x2c\x00\x00\x00\x00\x01\x00\x01\x00\x87\x00",
		"short sub-block":     "\x21\xfe\x05a",
		"no frame terminator": "\x2c\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x01a",
	} {
		if _, _, err := gifInfo(bytes.NewReader(append(slices.Clone(head), tail...))); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	if _, _, err := gifInfo(strings.NewReader("PNG89a\x01\x00\x01\x00\x00\x00\x00\x3b")); err == nil {
		t.Error("wrong signature: read")
	}
	if _, _, err := gifInfo(strings.NewReader("GIF89a\x01\x00\x01\x00\x80\x00\x00")); err == nil {
		t.Error("short global table: read")
	}
}

func TestPNGInfoRefusesDamage(t *testing.T) {
	chunk := func(length uint32, kind, body string) string {
		return string(binary.BigEndian.AppendUint32(nil, length)) + kind + body
	}
	for name, data := range map[string]string{
		"empty":           "",
		"short chunk":     chunk(9, "tEXt", "ab"),
		"huge length":     chunk(math.MaxUint32, "tEXt", ""),
		"short acTL":      chunk(2, "acTL", "ab\x00\x00\x00\x00") + chunk(0, "IDAT", ""),
		"cut acTL":        chunk(8, "acTL", "ab"),
		"too many chunks": strings.Repeat(chunk(0, "tEXt", "\x00\x00\x00\x00"), maxPNGChunks) + chunk(0, "IDAT", ""),
	} {
		if _, _, err := pngInfo(strings.NewReader(data)); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

func FuzzGIFInfo(f *testing.F) {
	f.Add(gifSeed(f))
	f.Fuzz(func(t *testing.T, data []byte) {
		frames, _, _ := gifInfo(bytes.NewReader(data))
		if frames < 0 || frames > maxGIFFrames || frames > len(data)/10 {
			t.Fatalf("%d frames in %d bytes", frames, len(data))
		}
	})
}

func FuzzPNGInfo(f *testing.F) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		f.Fatal(err)
	}
	f.Add(b.Bytes()[33:])
	f.Fuzz(func(t *testing.T, data []byte) {
		if frames, _, err := pngInfo(bytes.NewReader(data)); err == nil && frames < 1 {
			t.Fatalf("%d frames", frames)
		}
	})
}
