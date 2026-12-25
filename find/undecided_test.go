package find

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"io"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-avkit/avkit/container"
)

// wantUndecided asserts that no member is proposed, and that both sides are said.
func wantUndecided(t *testing.T, g Group, parts ...string) {
	t.Helper()
	if g.Reason.Code != "undecided" {
		t.Errorf("first %s, reason = %+v, want undecided", filepath.Base(g.Files[0].Path), g.Reason)
	}
	for _, part := range parts {
		if !strings.Contains(g.Reason.Text, part) {
			t.Errorf("reason %q lacks %q", g.Reason.Text, part)
		}
	}
	if n := g.Recoverable(); n != 0 {
		t.Errorf("recoverable = %d, want 0: nothing is proposed", n)
	}
}

// cleared is disc with the given alpha on its first n pixels.
func cleared(side, n int, alpha uint8) image.Image {
	m := image.NewNRGBA(image.Rect(0, 0, side, side))
	draw.Draw(m, m.Bounds(), disc(side), image.Point{}, draw.Src)
	for i := range n {
		m.Pix[4*i+3] = alpha
	}
	return m
}

// One pixel that is barely not opaque is not transparency.
func TestOnePixelOfAlpha254DoesNotBeatMorePixels(t *testing.T) {
	g := keeperOfPair(t, "a.png", pngBytes(t, cleared(160, 1, 254)), "b.png", pngBytes(t, disc(1280)))
	wantKeeper(t, g, "b.png", ReasonPixels, "1280x1280 vs 160x160")
}

// Real transparency on far fewer pixels cannot be weighed against the pixels.
func TestASmallTransparentCopyAgainstALargeOpaqueOneIsUndecided(t *testing.T) {
	g := keeperOfPair(t, "a.png", pngBytes(t, cleared(160, 30, 0)), "b.png", pngBytes(t, disc(1280)))
	wantUndecided(t, g, "transparent pixels vs none", "1280x1280 vs 160x160")
}

// desaturated is the picture's luminance stored as colour.
func desaturated(img image.Image) image.Image {
	b := img.Bounds()
	m := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			v := color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y
			m.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return m
}

func TestAColourJPEGAgainstItsDesaturatedCopies(t *testing.T) {
	photo := jpegBytes(t, disc(320), 90)
	g := keeperOfPair(t, "a.jpg", photo, "b.png", pngBytes(t, desaturated(disc(320))))
	wantUndecided(t, g, "color vs gray", "lossless png vs lossy jpeg")

	finer := jpegBytes(t, desaturated(disc(320)), 95)
	g = keeperOfPair(t, "a.jpg", photo, "b.jpg", padJPEG(finer, len(photo)+1000))
	wantKeeper(t, g, "a.jpg", ReasonColor, "color vs gray")
}

func TestAMonoLosslessAgainstAStereoLossyIsUndecided(t *testing.T) {
	a := func(codec, compression string, channels, rate int) *Properties {
		return &Properties{Duration: 10, Codec: codec, Compression: compression, Channels: channels,
			SampleRate: rate, Bitrate: 64000, BitDepth: 16}
	}
	mono, stereo := a("fLaC", "lossless", 1, 44100), a("mp3", "lossy", 2, 44100)
	for _, g := range []Group{ranked("audio", nil, mono, stereo), ranked("audio", nil, stereo, mono)} {
		wantUndecided(t, g, "2 channel(s) vs 1 channel(s)", "lossless fLaC vs lossy mp3")
	}
	// Half the audible sample rate is as clear as losslessness.
	wantUndecided(t, ranked("audio", nil, a("mp3", "lossy", 1, 44100), a("mp3", "lossy", 2, 22050)),
		"44100 Hz vs 22050 Hz")
	// A little less of it is not.
	if g := ranked("audio", nil, a("mp3", "lossy", 1, 44100), a("mp3", "lossy", 2, 32000)); g.Files[0].Path != "b" ||
		g.Reason.Code != ReasonChannels {
		t.Errorf("32 kHz stereo: first %s, %+v", g.Files[0].Path, g.Reason)
	}
}

func TestASmallAnimationAgainstALargeStillIsUndecided(t *testing.T) {
	indexed, _ := poster(160)
	other := *indexed
	other.Pix = slices.Clone(indexed.Pix)
	copy(other.Pix[3200:], make([]byte, 1600))
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{indexed, &other}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	_, flat := poster(640)
	g := keeperOfPair(t, "a.gif", b.Bytes(), "b.jpg", jpegBytes(t, flat, 90))
	wantUndecided(t, g, "2 frames vs 1", "640x640 vs 160x160")
}

// The keeper must hold what any member holds: a moderately larger picture that
// lacks it does not decide either.
func TestAKeeperThatLacksAFeatureIsNotProposed(t *testing.T) {
	p := func(side int, colour string) *Properties {
		return &Properties{Width: side, Height: side, Codec: "png", Compression: "lossless", Color: colour,
			BitDepth: 8, Frames: 1, Transparency: "none"}
	}
	wantUndecided(t, ranked("near", nil, p(320, "color"), p(400, "gray")), "color vs gray", "400x400 vs 320x320")
	// A member that holds it and loses nothing is proposed, whatever a smaller
	// one holds too.
	for _, g := range []Group{
		ranked("near", nil, p(640, "color"), p(160, "color"), p(640, "gray")),
		ranked("near", nil, p(640, "gray"), p(160, "color"), p(640, "color")),
	} {
		if g.Reason.Code != ReasonColor || g.Files[0].Properties.Width != 640 || g.Files[0].Properties.Color != "color" {
			t.Errorf("%+v %+v", g.Files[0].Properties, g.Reason)
		}
	}
}

func TestBeingUndecidedDoesNotDependOnTheOrderOfMembers(t *testing.T) {
	r := rand.New(rand.NewSource(24))
	pick := func(s ...string) string { return s[r.Intn(len(s))] }
	verdicts := map[bool]int{}
	for range 3000 {
		var ps []*Properties
		for range 2 + r.Intn(4) {
			ps = append(ps, &Properties{
				Width: []int{0, 100, 101, 200}[r.Intn(4)], Height: 100, Codec: pick("png", "jpeg", "gif"),
				Compression: pick("", "lossless", "lossy"), Color: pick("", "color", "gray", "palette"),
				BitDepth: 8, JPEGQuantSum: 100 * r.Intn(3), Frames: r.Intn(3),
				Transparency: pick("", "none", "used"),
			})
		}
		want := ranked("near", nil, ps...).Reason.Code == "undecided"
		verdicts[want]++
		r.Shuffle(len(ps), func(i, j int) { ps[i], ps[j] = ps[j], ps[i] })
		if got := ranked("near", nil, ps...).Reason.Code == "undecided"; got != want {
			t.Fatalf("undecided %v then %v: %+v", want, got, ps)
		}
	}
	// Both answers must have been given many times, or this shows nothing.
	if verdicts[true] < 300 || verdicts[false] < 300 {
		t.Errorf("undecided %d times, decided %d times", verdicts[true], verdicts[false])
	}
}

// transportStream muxes the video of one fixture with the sound of another into
// an MPEG-TS, and declares the sound as LATM AAC (stream type 0x11), which
// go-avkit does not list.
func transportStream(t *testing.T, video, audio string) []byte {
	t.Helper()
	var out bytes.Buffer
	m := container.NewTSMuxer(&out)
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
	return asLATM(t, out.Bytes())
}

// asLATM rewrites every program map table so that an ADTS AAC stream (0x0f) is
// declared as LATM (0x11), with the section's CRC made right again.
func asLATM(t *testing.T, data []byte) []byte {
	t.Helper()
	changed := 0
	for p := 0; p+188 <= len(data); p += 188 {
		packet := data[p : p+188]
		if packet[1]&0x40 == 0 || packet[3]&0x10 == 0 {
			continue
		}
		at := 4
		if packet[3]&0x20 != 0 {
			at += 1 + int(packet[4])
		}
		at += 1 + int(packet[at]) // the pointer field
		if at+12 > 188 || packet[at] != 0x02 {
			continue
		}
		end := at + 3 + (int(packet[at+1]&0x0f)<<8 | int(packet[at+2])) - 4
		for es := at + 12 + (int(packet[at+10]&0x0f)<<8 | int(packet[at+11])); es+5 <= end; {
			if packet[es] == 0x0f {
				packet[es] = 0x11
				changed++
			}
			es += 5 + (int(packet[es+3]&0x0f)<<8 | int(packet[es+4]))
		}
		crc := uint32(0xffffffff)
		for _, b := range packet[at:end] {
			crc ^= uint32(b) << 24
			for range 8 {
				if crc&0x80000000 != 0 {
					crc = crc<<1 ^ 0x04c11db7
				} else {
					crc <<= 1
				}
			}
		}
		packet[end], packet[end+1], packet[end+2], packet[end+3] = byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc)
	}
	if changed == 0 {
		t.Fatal("no AAC stream declared")
	}
	return data
}

// go-avkit lists no audio track for a stream type it does not know: the sound of
// such a transport stream is unknown, not absent.
func TestATransportStreamWithAnUnlistedAudioStreamIsNotSilent(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "a.ts", transportStream(t, "clip-360p.mp4", "melody.m4a"))
	put(t, dir, "b.mp4", withSound(t, "clip-90p.mp4", "melody.m4a"))
	g := only(t, dir, func(r Result) []Group { return r.Video })
	// a.ts has more pixels, but whether it has the sound of b.mp4 is unknown.
	wantUndecided(t, g, "b.mp4 is known to have sound", "a.ts is better on dimensions")
	if got := g.Files[0].Properties.Sound; got != "" {
		t.Errorf("sound = %q, want unknown", got)
	}
	if !hasCaveat(g, "sound not compared") {
		t.Errorf("caveats = %q", g.Reason.Caveats)
	}
}

// animation is n frames of disc in 16 browns, one row blanked differently on
// each so that no two neighbours are alike.
func animation(t *testing.T, side, n int) []byte {
	t.Helper()
	indexed, _ := poster(side)
	g := &gif.GIF{}
	for i := range n {
		frame := *indexed
		frame.Pix = slices.Clone(indexed.Pix)
		if i > 0 {
			copy(frame.Pix[i*side:], make([]byte, side))
		}
		g.Image, g.Delay = append(g.Image, &frame), append(g.Delay, 10)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A cut animation does not beat the full one, and when it is far larger the two
// cannot be weighed.
func TestACutAnimationDoesNotBeatTheFullOne(t *testing.T) {
	g := keeperOfPair(t, "a.gif", animation(t, 324, 2), "b.gif", animation(t, 320, 100))
	wantKeeper(t, g, "b.gif", ReasonAnimation, "100 frames vs 2")

	g = keeperOfPair(t, "a.gif", animation(t, 640, 2), "b.gif", animation(t, 160, 100))
	wantUndecided(t, g, "100 frames vs 2", "640x640 vs 160x160")
}

// The count of a damaged file is only a lower bound: it is not compared, and
// the group says so.
func TestTheFrameCountOfADamagedAnimationIsNotCompared(t *testing.T) {
	cut := animation(t, 320, 3)
	cut = cut[:len(cut)-20]
	g := keeperOfPair(t, "a.gif", cut, "b.gif", animation(t, 320, 2))
	if g.Reason.Code == ReasonAnimation || !hasCaveat(g, "frame count not compared") {
		t.Errorf("first %s, %+v", filepath.Base(g.Files[0].Path), g.Reason)
	}
}

// A palette of greys is indexed as well as grey.
func TestAGreyPaletteIsStillAPalette(t *testing.T) {
	src := disc(320)
	pal := make(color.Palette, 16)
	for i := range pal {
		pal[i] = color.Gray{uint8(i * 17)}
	}
	indexed := image.NewPaletted(src.Bounds(), pal)
	draw.Draw(indexed, indexed.Bounds(), src, image.Point{}, draw.Src)
	reduced := pngBytes(t, indexed)

	g := keeperOfPair(t, "a.png", reduced, "b.jpg", jpegBytes(t, grey(320, 8), 95))
	if g.Reason.Code == ReasonCompression || !hasCaveat(g, paletteCaveat) {
		t.Errorf("against JPEG: first %s, %+v", filepath.Base(g.Files[0].Path), g.Reason)
	}
	for _, f := range g.Files {
		if p := f.Properties; strings.HasSuffix(f.Path, ".png") && (!p.Indexed || p.Color != "gray") {
			t.Errorf("properties = %+v, want indexed and gray", p)
		}
	}

	// The 8-bit original wins by what it stores, even as the smaller file.
	original := pngBytes(t, grey(320, 8))
	larger := append(slices.Clone(reduced), make([]byte, len(original))...)
	g = keeperOfPair(t, "a.png", larger, "b.png", original)
	wantKeeper(t, g, "b.png", ReasonCompression, "lossless png vs palette png")
}

// 2^18 samples of 2^31 ticks and 2^15 channels multiply to 2^64.
func TestASampleTableThatWrapsHasNoBitDepth(t *testing.T) {
	samples := make([]container.Sample, 1<<18)
	for i := range samples {
		samples[i].Duration = 1 << 31
	}
	p := &Properties{}
	cfg := container.TrackConfig{Codec: "ipcm", Channels: 1 << 15, Timescale: 48000, SampleRate: 48000}
	measureSamples(p, cfg, samples)
	if p.BitDepth != 0 {
		t.Errorf("bit depth = %d, want unknown", p.BitDepth)
	}
	for _, c := range []struct {
		bytes, ticks, ch int64
		want             int
	}{{400, 100, 2, 16}, {1600, 100, 2, 64}, {1800, 100, 2, 0}, {401, 100, 2, 0}} {
		if got := pcmBitDepth(c.bytes, c.ticks, c.ch); got != c.want {
			t.Errorf("pcmBitDepth(%d, %d, %d) = %d, want %d", c.bytes, c.ticks, c.ch, got, c.want)
		}
	}
}

// A note must not compare what cannot be: a quantiser table against a file that
// has none, a bit depth against a lossy file, a bitrate against a lossless one,
// a rate above 44.1 kHz against one below it.
func TestNoNoteComparesWhatCannotBeCompared(t *testing.T) {
	picture := func(side int, codec, compression string, sum int) *Properties {
		return &Properties{Width: side, Height: side, Codec: codec, Compression: compression, Color: "color",
			BitDepth: 8, JPEGQuantSum: sum, Frames: 1, Transparency: "none"}
	}
	sound := func(seconds float64, codec, compression string, depth, rate int) *Properties {
		return &Properties{Duration: seconds, Codec: codec, Compression: compression, Channels: 2,
			BitDepth: depth, SampleRate: rate, Bitrate: 128000}
	}
	for _, c := range []struct {
		kind, absent string
		a, b         *Properties
	}{
		{"near", "JPEG quantisation", picture(640, "jpeg", "lossy", 3000), picture(320, "png", "lossless", 0)},
		{"audio", "bit depth", sound(10, "mp3", "lossy", 0, 44100), sound(5, "fLaC", "lossless", 16, 44100)},
		{"audio", "bitrate", sound(10, "fLaC", "lossless", 16, 44100), sound(5, "mp3", "lossy", 0, 44100)},
		{"audio", "sample rate above 44.1 kHz", sound(10, "mp3", "lossy", 0, 22050), sound(5, "mp3", "lossy", 0, 44100)},
	} {
		g := ranked(c.kind, nil, c.a, c.b)
		if g.Files[0].Path != "a" || hasCaveat(g, "better on "+c.absent) {
			t.Errorf("%s: first %s, %+v", c.absent, g.Files[0].Path, g.Reason)
		}
	}
}
