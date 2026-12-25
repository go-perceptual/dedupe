package find

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"math/rand"
	"testing"
)

// held are the things a proposed keeper must not lack, each as "known to hold
// it". Written from the properties, not from the criteria they are checked
// against.
var held = map[string]map[string]func(p *Properties) bool{
	"near": {
		"integrity":    func(p *Properties) bool { return !p.framesAtLeast },
		"animation":    func(p *Properties) bool { return p.Frames > 1 },
		"transparency": func(p *Properties) bool { return p.Transparency == "used" },
		"colour":       func(p *Properties) bool { return colourOf(p) == "color" },
		"dimensions":   func(p *Properties) bool { return p.Width > 0 && p.Height > 0 },
	},
	"video": {
		"sound":      func(p *Properties) bool { return p.Sound == "yes" },
		"duration":   func(p *Properties) bool { return p.Duration > 0 },
		"dimensions": func(p *Properties) bool { return p.Width > 0 && p.Height > 0 },
	},
	"audio": {
		"channels":    func(p *Properties) bool { return p.Channels > 1 },
		"duration":    func(p *Properties) bool { return p.Duration > 0 },
		"sample rate": func(p *Properties) bool { return p.SampleRate > 0 },
	},
}

// Over random groups with random unknowns: no keeper is ever proposed that lacks,
// or is not known to hold, what another member is known to hold, however the
// members are ordered.
func TestNoKeeperLacksWhatAnotherMemberHolds(t *testing.T) {
	r := rand.New(rand.NewSource(25))
	pick := func(s ...string) string { return s[r.Intn(len(s))] }
	n := func(v ...int) int { return v[r.Intn(len(v))] }
	member := func() *Properties {
		if r.Intn(30) == 0 {
			return nil
		}
		p := &Properties{
			Width: n(0, 100, 101, 200, 320), Height: 100, Codec: pick("png", "jpeg", "gif", "avc1", "mp3"),
			Compression: pick("", "lossless", "lossy"), Color: pick("", "color", "gray", "palette"),
			BitDepth: n(0, 8, 16), JPEGQuantSum: n(0, 100, 200), Frames: n(0, 1, 2, 100),
			Transparency: pick("", "none", "used"), Sound: pick("", "none", "yes"),
			Duration: float64(n(0, 4, 10)), FrameRate: float64(n(0, 25, 50)), Bitrate: int64(n(0, 64000, 900000)),
			SampleRate: n(0, 22050, 44100, 96000), Channels: n(0, 1, 2),
		}
		p.framesAtLeast = r.Intn(8) == 0
		return p
	}
	for _, kind := range []string{"near", "video", "audio"} {
		verdicts := map[bool]int{}
		for range 20000 {
			ps := []*Properties{member(), member()}
			for range r.Intn(4) {
				// Copies of a member, altered in one thing, so that there are
				// groups that can be decided.
				p := member()
				if q := ps[r.Intn(len(ps))]; q != nil && r.Intn(2) == 0 {
					c := *q
					c.Sound, c.Channels, c.Transparency = pick("", "none", "yes"), n(0, 1, 2), pick("", "none", "used")
					p = &c
				}
				ps = append(ps, p)
			}
			r.Shuffle(len(ps), func(i, j int) { ps[i], ps[j] = ps[j], ps[i] })
			g := ranked(kind, nil, ps...)
			verdicts[g.Undecided()]++
			if g.Undecided() {
				continue
			}
			for name, has := range held[kind] {
				for _, f := range g.Files[1:] {
					keeper := g.Files[0].Properties
					if f.Properties != nil && has(f.Properties) && (keeper == nil || !has(keeper)) {
						t.Fatalf("%s: proposed without %s:\n keeper %+v\n other  %+v\n reason %+v",
							kind, name, keeper, f.Properties, g.Reason)
					}
				}
			}
		}
		if verdicts[true] < 100 || verdicts[false] < 100 {
			t.Errorf("%s: undecided %d times, decided %d times", kind, verdicts[true], verdicts[false])
		}
	}
}

func TestADamagedGIFDoesNotBeatAWholeOne(t *testing.T) {
	damaged := animation(t, 324, 3)
	damaged = damaged[:len(damaged)*2/3]
	full := animation(t, 320, 100)
	g := keeperOfPair(t, "cut.gif", damaged, "full.gif", full)
	wantKeeper(t, g, "full.gif", ReasonDamaged, "a whole file vs a damaged one")

	// A third, half-downloaded copy must not let the short animation win.
	dir := t.TempDir()
	put(t, dir, "cut.gif", animation(t, 324, 2))
	put(t, dir, "full.gif", full)
	put(t, dir, "half.gif", full[:len(full)/2])
	g = only(t, dir, func(r Result) []Group { return r.Near })
	wantUndecided(t, g, "full.gif", "frame", "cut.gif")
}

// What is known about two members stays known whatever a third one hides.
// With a member nothing is known about, no criterion ranks the group: what two
// others hold against each other is still said as such, both sides of it.
func TestAThirdUnknownMemberLeavesBothSidesSaid(t *testing.T) {
	colour := &Properties{Width: 320, Height: 320, Codec: "jpeg", Compression: "lossy", Color: "color"}
	grey := &Properties{Width: 320, Height: 320, Codec: "png", Compression: "lossless", Color: "gray"}
	wantUndecided(t, ranked("near", nil, colour, grey, &Properties{}),
		"a has the better colour", "b is better on compression")
}

func TestAThirdUnknownMemberDoesNotHideASound(t *testing.T) {
	v := func(side, bitrate int, sound string) *Properties {
		return &Properties{Width: side * 16 / 9, Height: side, Codec: "avc1", Compression: "lossy", Duration: 10,
			FrameRate: 25, Bitrate: int64(bitrate), Sound: sound}
	}
	wantKeeper(t, ranked("video", nil, v(720, 900000, "yes"), v(720, 1000000, "none")), "a", ReasonSound, "a sound track")
	wantUndecided(t, ranked("video", nil, v(720, 900000, "yes"), v(720, 1000000, "none"), v(180, 1000, "")),
		"a has the better sound", "b is better on bitrate")
	// The only copy with sound is smaller than a silent one of unknown sound.
	wantUndecided(t, ranked("video", nil, v(360, 100000, ""), v(356, 100000, "yes")),
		"b is known to have sound, which could not be established for a")
}

// A picture too large to decode is not proposed over one known to hold what it
// may lack.
func TestAPictureTooLargeToInspectIsNotProposedOverAFeature(t *testing.T) {
	old := maxInspectPixels
	maxInspectPixels = 330 * 330
	defer func() { maxInspectPixels = old }()
	g := keeperOfPair(t, "a.png", pngBytes(t, desaturated(disc(400))), "b.jpg", jpegBytes(t, disc(320), 90))
	wantUndecided(t, g, "b.jpg is known to have colour, which could not be established for a.png")
	g = keeperOfPair(t, "a.png", pngBytes(t, cleared(400, 1, 254)), "b.png", pngBytes(t, cleared(320, 2000, 0)))
	wantUndecided(t, g, "b.png is known to have transparency, which could not be established for a.png")
}

// A GIF frame may carry its own palette: a grey global one proves nothing.
func TestALocalColourPaletteIsSeen(t *testing.T) {
	const side = 160
	greys := make(color.Palette, 16)
	for i := range greys {
		greys[i] = color.RGBA{uint8(16 * i), uint8(16 * i), uint8(16 * i), 255}
	}
	indexed, _ := poster(side)
	frame := *indexed
	var b bytes.Buffer
	err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{&frame}, Delay: []int{0},
		Config: image.Config{ColorModel: greys, Width: side, Height: side}})
	if err != nil {
		t.Fatal(err)
	}
	grey := image.NewGray(frame.Bounds())
	draw.Draw(grey, grey.Bounds(), &frame, image.Point{}, draw.Src)
	g := keeperOfPair(t, "a.gif", b.Bytes(), "b.png", pngBytes(t, grey))
	wantUndecided(t, g, "color vs gray", "lossless png vs palette gif")
}

func TestAFewTransparentPixelsAreSaid(t *testing.T) {
	g := keeperOfPair(t, "a.png", pngBytes(t, cleared(1280, 160, 0)), "b.png", pngBytes(t, disc(160)))
	wantKeeper(t, g, "a.png", ReasonPixels, "1280x1280 vs 160x160")
	want := fmt.Sprintf("a.png has a few transparent pixels (at most 1 in %d), counted as none", colorShare)
	if !hasCaveat(g, want) {
		t.Errorf("caveats = %q, want %q", g.Reason.Caveats, want)
	}
}

// An animated PNG is what it holds, not what it declares.
func TestAnAPNGThatDeclaresFramesItDoesNotHoldIsDamaged(t *testing.T) {
	small := apng(pngBytes(t, disc(160)), 100, 1)
	g := keeperOfPair(t, "a.png", small, "b.png", pngBytes(t, disc(320)))
	wantKeeper(t, g, "b.png", ReasonDamaged, "a whole file vs a damaged one")
	// One that holds what it declares is an animation.
	g = keeperOfPair(t, "a.png", apng(pngBytes(t, disc(160)), 3, 3), "b.png", pngBytes(t, disc(320)))
	wantUndecided(t, g, "3 frames vs 1")
}
