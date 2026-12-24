package quality

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"testing"

	"golang.org/x/image/draw"
)

// photo makes a picture with structure at every scale, down to the pixel.
func photo(w, h int, seed uint64) *image.RGBA {
	r := rand.New(rand.NewPCG(seed, 7))
	v := make([]float64, w*h)
	for _, o := range []struct {
		step int
		amp  float64
	}{{64, 55}, {16, 28}, {4, 30}, {2, 18}, {1, 3}} {
		gw, gh := w/o.step+2, h/o.step+2
		g := make([]float64, gw*gh)
		for i := range g {
			g[i] = (r.Float64() - 0.5) * 2 * o.amp
		}
		for y := range h {
			for x := range w {
				i, j := x/o.step, y/o.step
				fx, fy := float64(x%o.step)/float64(o.step), float64(y%o.step)/float64(o.step)
				top := g[j*gw+i]*(1-fx) + g[j*gw+i+1]*fx
				low := g[(j+1)*gw+i]*(1-fx) + g[(j+1)*gw+i+1]*fx
				v[y*w+x] += top*(1-fy) + low*fy
			}
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i, x := range v {
		l := min(max(math.Round(128+x), 0), 255)
		img.SetRGBA(i%w, i/w, color.RGBA{uint8(l), uint8(l), uint8(min(l+6, 255)), 255})
	}
	return img
}

// grained adds independent noise of the given amplitude to every pixel.
func grained(img *image.RGBA, amp float64) *image.RGBA {
	r := rand.New(rand.NewPCG(11, 13))
	d := image.NewRGBA(img.Rect)
	for i := 0; i < len(img.Pix); i += 4 {
		n := (r.Float64() - 0.5) * 2 * amp
		for c := range 3 {
			d.Pix[i+c] = uint8(min(max(math.Round(float64(img.Pix[i+c])+n), 0), 255))
		}
		d.Pix[i+3] = 255
	}
	return d
}

func compressed(t testing.TB, img image.Image, q int) image.Image {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
		t.Fatal(err)
	}
	d, err := jpeg.Decode(&b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func resized(img image.Image, w, h int, s draw.Scaler) *image.RGBA {
	d := image.NewRGBA(image.Rect(0, 0, w, h))
	s.Scale(d, d.Bounds(), img, img.Bounds(), draw.Src, nil)
	return d
}

// softened blurs with a 1-2-1 kernel, or sharpens with a negative amount.
func softened(img *image.RGBA, amount float64) *image.RGBA {
	d := image.NewRGBA(img.Rect)
	w, h := img.Rect.Dx(), img.Rect.Dy()
	for y := range h {
		for x := range w {
			for c := range 4 {
				var sum float64
				for j := -1; j <= 1; j++ {
					for i := -1; i <= 1; i++ {
						xx, yy := min(max(x+i, 0), w-1), min(max(y+j, 0), h-1)
						sum += float64((2-abs(i))*(2-abs(j))) * float64(img.Pix[img.PixOffset(xx, yy)+c])
					}
				}
				p := float64(img.Pix[img.PixOffset(x, y)+c])
				d.Pix[d.PixOffset(x, y)+c] = uint8(min(max(math.Round(p+amount*(sum/16-p)), 0), 255))
			}
		}
	}
	return d
}

func abs(x int) int { return max(x, -x) }

func cropped(img image.Image, dx, dy int) *image.RGBA {
	b := img.Bounds()
	d := image.NewRGBA(image.Rect(0, 0, b.Dx()-dx, b.Dy()-dy))
	draw.Draw(d, d.Bounds(), img, b.Min.Add(image.Pt(dx, dy)), draw.Src)
	return d
}

const side = 512

// want judges a and b in both orders.
func want(t *testing.T, name string, good, bad image.Image) {
	t.Helper()
	for i, pair := range [][]image.Image{{good, bad}, {bad, good}} {
		if v := (Pixels{}).Judge(pair); v.Best != i || v.Uncertain || v.Equivalent || v.Reason == "" {
			t.Errorf("%s, order %d: best %d, uncertain %v: %s", name, i, v.Best, v.Uncertain, v.Reason)
		}
	}
}

func noWinner(t *testing.T, name string, pictures ...image.Image) Verdict {
	t.Helper()
	v := (Pixels{}).Judge(pictures)
	if v.Best != -1 || v.Uncertain == v.Equivalent || v.Reason == "" {
		t.Errorf("%s: best %d, uncertain %v, equivalent %v: %s", name, v.Best, v.Uncertain, v.Equivalent, v.Reason)
	}
	return v
}

func TestCompression(t *testing.T) {
	o := photo(side, side, 1)
	fine, coarse := compressed(t, o, 92), compressed(t, o, 50)
	want(t, "jpeg 92 over 50", fine, coarse)
	light := compressed(t, o, 75)
	want(t, "original over jpeg 75 as pixels", o, light)
	want(t, "jpeg 85 over jpeg 50 saved again at 95", compressed(t, o, 85), compressed(t, coarse, 95))
	want(t, "cropped original over cropped jpeg", cropped(o, 3, 5), cropped(light, 3, 5))

	m := Measure(cropped(coarse, 3, 5))
	if q := m.Quantisation; !q.Detected || q.OffsetX != 5 || q.OffsetY != 3 || q.Quality < 40 || q.Quality > 60 {
		t.Errorf("lattice of a cropped jpeg 50: %+v", q)
	}
	if g := m.Grid; g.OffsetX != 5 || g.OffsetY != 3 || g.Strength <= 0.05 {
		t.Errorf("grid of a cropped jpeg 50: %+v", g)
	}
	if m := Measure(o); m.Quantisation.Detected || m.Unfit != "" || m.HighDetail <= 0 {
		t.Errorf("an untouched picture: %+v", m)
	}
}

func TestDetail(t *testing.T) {
	o := photo(side, side, 2)
	up := resized(o, 2*side, 2*side, draw.CatmullRom)
	want(t, "original over its enlargement", o, up)
	want(t, "original over repeated pixels", o, resized(o, 2*side, 2*side, draw.NearestNeighbor))
	fine := grained(photo(2*side, 2*side, 2), 8)
	want(t, "larger with real detail", fine, resized(fine, side, side, draw.CatmullRom))
	want(t, "original over blurred", o, softened(softened(o, 1), 1))
	nearest := resized(resized(o, side/2, side/2, draw.CatmullRom), side, side, draw.NearestNeighbor)
	want(t, "original over reduced then repeated", o, nearest)
}

func TestNoWinner(t *testing.T) {
	o := photo(side, side, 3)
	if v := noWinner(t, "same pixels", o, o); !v.Equivalent {
		t.Error("the same pixels are not called equivalent")
	}
	noWinner(t, "sharpened", o, softened(o, -1))
	noWinner(t, "another picture", o, photo(side, side, 4))
	noWinner(t, "another shape", o, cropped(o, 0, 100))
	noWinner(t, "nothing", []image.Image{}...)
	noWinner(t, "one", o)
	many := make([]image.Image, MaxGroup+1)
	for i := range many {
		many[i] = image.NewGray(image.Rect(0, 0, 1, 1))
	}
	noWinner(t, "too many", many...)
}

func TestGroup(t *testing.T) {
	o := photo(side, side, 5)
	v := (Pixels{}).Judge([]image.Image{compressed(t, o, 50), compressed(t, o, 75), compressed(t, o, 95)})
	if v.Best != 2 || len(v.Measurements) != 3 || len(v.Caveats) == 0 {
		t.Errorf("best %d: %s", v.Best, v.Reason)
	}
	noWinner(t, "group with a stranger", compressed(t, o, 50), compressed(t, o, 95), photo(side, side, 6))
}

func TestUnfit(t *testing.T) {
	flat := image.NewGray(image.Rect(0, 0, side, side))
	for i := range flat.Pix {
		flat.Pix[i] = uint8(120 + i%3)
	}
	dark := image.NewRGBA(image.Rect(0, 0, side, side))
	for i, p := range photo(side, side, 8).Pix {
		dark.Pix[i] = max(p, 110) - 110
	}
	// Black text lines on white.
	page := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			c := color.NRGBA{255, 255, 255, 255}
			if y%20 < 8 && x%11 < 4 {
				c = color.NRGBA{0, 0, 0, 255}
			}
			page.SetNRGBA(x, y, c)
		}
	}
	for _, c := range []struct {
		why string
		img image.Image
	}{
		{UnfitTiny, photo(100, side, 8)},
		{UnfitFlat, flat},
		{UnfitDark, dark},
		{UnfitSynthetic, page},
	} {
		if got := Measure(c.img).Unfit; got != c.why {
			t.Errorf("unfit %q, want %q", got, c.why)
		}
		if v := noWinner(t, c.why, c.img, c.img); !v.Uncertain {
			t.Errorf("%s: not uncertain", c.why)
		}
	}
}

func TestLargeIsSampled(t *testing.T) {
	o := photo(1600, 1200, 9)
	coarse := compressed(t, o, 50)
	m := Measure(coarse)
	if !m.Sampled || !m.Quantisation.Detected || m.Width != 1600 || m.Height != 1200 {
		t.Errorf("%+v", m)
	}
	v := (Pixels{}).Judge([]image.Image{compressed(t, o, 92), coarse})
	if v.Best != 0 || len(v.Caveats) < 2 {
		t.Errorf("best %d, caveats %v: %s", v.Best, v.Caveats, v.Reason)
	}
}

func BenchmarkMeasure(b *testing.B) {
	img := compressed(b, photo(1280, 960, 10), 80)
	b.ReportAllocs()
	for b.Loop() {
		Measure(img)
	}
}
