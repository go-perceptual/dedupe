package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/image/draw"

	"github.com/go-perceptual/dedupe/quality"
)

// file is one variant as a user would hold it on disk.
type file struct {
	codec string // "jpeg" or "png"
	data  []byte
	pix   image.Image
}

func toRGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	d := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(d, d.Bounds(), img, b.Min, draw.Src)
	return d
}

func decoded(codec string, data []byte) file {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		panic(err) // our own encoder wrote it
	}
	return file{codec, data, img}
}

func asJPEG(img image.Image, q int) file {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
		panic(err)
	}
	return decoded("jpeg", b.Bytes())
}

func asPNG(img image.Image) file {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return decoded("png", b.Bytes())
}

// lanczos is the three-lobed kernel x/image does not ship.
var lanczos = &draw.Kernel{Support: 3, At: func(t float64) float64 {
	if t == 0 {
		return 1
	}
	x := math.Pi * t
	return 3 * math.Sin(x) * math.Sin(x/3) / (x * x)
}}

func scale(img image.Image, f float64, s draw.Scaler) image.Image {
	b := img.Bounds()
	d := image.NewRGBA(image.Rect(0, 0, int(math.Round(float64(b.Dx())*f)), int(math.Round(float64(b.Dy())*f))))
	s.Scale(d, d.Bounds(), img, b, draw.Src, nil)
	return d
}

func crop(img image.Image, dx, dy int) image.Image {
	b := img.Bounds()
	d := image.NewRGBA(image.Rect(0, 0, b.Dx()-dx, b.Dy()-dy))
	draw.Draw(d, d.Bounds(), img, b.Min.Add(image.Pt(dx, dy)), draw.Src)
	return d
}

// filter adds to each channel amount times its difference from a Gaussian
// blur: -1 blurs, positive sharpens.
func filter(img image.Image, sigma, amount float64) image.Image {
	src := toRGBA(img)
	radius := int(math.Ceil(3 * sigma))
	k := make([]float64, 2*radius+1)
	sum := 0.0
	for i := range k {
		x := float64(i - radius)
		k[i] = math.Exp(-x * x / (2 * sigma * sigma))
		sum += k[i]
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	pass := func(in []float64, dx, dy int) []float64 {
		out := make([]float64, len(in))
		for y := range h {
			for x := range w {
				for c := range 3 {
					v := 0.0
					for i, weight := range k {
						xx := min(max(x+(i-radius)*dx, 0), w-1)
						yy := min(max(y+(i-radius)*dy, 0), h-1)
						v += weight * in[(yy*w+xx)*4+c]
					}
					out[(y*w+x)*4+c] = v / sum
				}
			}
		}
		return out
	}
	in := make([]float64, len(src.Pix))
	for i, p := range src.Pix {
		in[i] = float64(p)
	}
	blurred := pass(pass(in, 1, 0), 0, 1)
	d := image.NewRGBA(src.Rect)
	for i, p := range src.Pix {
		if i%4 == 3 {
			d.Pix[i] = p
			continue
		}
		v := in[i] + amount*(in[i]-blurred[i])
		d.Pix[i] = uint8(min(max(math.Round(v), 0), 255))
	}
	return d
}

func noise(img image.Image, sigma float64) image.Image {
	d := toRGBA(img)
	r := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < len(d.Pix); i += 4 {
		n := r.NormFloat64() * sigma
		for c := range 3 {
			d.Pix[i+c] = uint8(min(max(math.Round(float64(d.Pix[i+c])+n), 0), 255))
		}
	}
	return d
}

// kind is what a right judge answers.
type kind int

const (
	firstBetter kind = iota // the first file is the better one
	noWinner                // neither must be preferred (sharpening, noise)
)

type trial struct {
	name        string
	truth       kind
	first, more file
}

// trials makes the variants of one original.
func trials(o image.Image) []trial {
	orig := asPNG(o)
	q92 := asJPEG(o, 92)
	var t []trial
	add := func(name string, good, bad file) { t = append(t, trial{name, firstBetter, good, bad}) }
	for _, q := range [][2]int{{90, 60}, {80, 40}, {95, 75}} {
		add(fmt.Sprintf("jpeg %d over %d", q[0], q[1]), asJPEG(o, q[0]), asJPEG(o, q[1]))
	}
	q60, q75 := asJPEG(o, 60), asJPEG(o, 75)
	add("original over png from jpeg 60", orig, asPNG(q60.pix))
	add("jpeg 92 over png from jpeg 75", q92, asPNG(q75.pix))
	add("jpeg 85 over jpeg 60 re-saved 95", asJPEG(o, 85), asJPEG(q60.pix, 95))
	for _, s := range []struct {
		name string
		s    draw.Scaler
	}{{"nearest", draw.NearestNeighbor}, {"bilinear", draw.BiLinear}, {"bicubic", draw.CatmullRom}, {"lanczos", lanczos}} {
		for _, f := range []float64{1.5, 2} {
			add(fmt.Sprintf("original over %g× %s", f, s.name), q92, asJPEG(scale(o, f, s.s), 92))
		}
	}
	add("original over 2× bicubic of jpeg 70, png", q92, asPNG(scale(asJPEG(o, 70).pix, 2, draw.CatmullRom)))
	half := scale(o, 0.5, draw.CatmullRom)
	add("original over reduced then enlarged", q92, asJPEG(scale(half, 2, draw.CatmullRom), 92))
	add("original over reduced by half", q92, asJPEG(half, 92))
	add("original over reduced by 1.5", q92, asJPEG(scale(o, 1/1.5, draw.CatmullRom), 92))
	add("jpeg 75 over reduced by half", q75, asJPEG(half, 92))
	add("jpeg 60 over reduced by half", q60, asJPEG(half, 92))
	add("cropped original over cropped jpeg 60, png", asPNG(crop(o, 3, 5)), asPNG(crop(q60.pix, 3, 5)))
	add("cropped jpeg 90 over cropped jpeg 50 re-saved", asJPEG(crop(asJPEG(o, 90).pix, 5, 2), 95), asJPEG(crop(asJPEG(o, 50).pix, 5, 2), 95))
	add("original over blur 0.7", q92, asJPEG(filter(o, 0.7, -1), 92))
	add("original over blur 1.0", q92, asJPEG(filter(o, 1.0, -1), 92))
	t = append(t,
		trial{"sharpened: no winner", noWinner, q92, asJPEG(filter(o, 1.0, 1.0), 92)},
		trial{"noise added: no winner", noWinner, q92, asJPEG(noise(o, 4), 92)},
		trial{"same pixels, png and png: no winner", noWinner, orig, asPNG(orig.pix)},
	)
	return t
}

// answer is what a judge said of a pair: the index preferred, or -1.
type answer struct {
	best   int
	detail string
}

type scorer interface{ score(a, b file) answer }

// pixels adapts any [quality.Judge].
type pixels struct{ judge quality.Judge }

func (p pixels) score(a, b file) answer {
	v := p.judge.Judge([]image.Image{a.pix, b.pix})
	d := v.Reason
	for _, m := range v.Measurements {
		d += fmt.Sprintf("\n      %dx%d unfit=%q detected=%v level=%.3f grid=%.2f repeated=%.2f high=%.4f", m.Width, m.Height, m.Unfit,
			m.Quantisation.Detected, m.Quantisation.Level, m.Grid.Strength, m.Repeated, m.HighDetail)
	}
	return answer{v.Best, d}
}

// declared ranks on what files declare, as the order proposed in pull request
// #8 does. It is a reimplementation of that order, not its code: pixel count,
// colour, lossless before lossy, smaller JPEG quantisation sum, then the
// larger file.
type declared struct{}

func (declared) score(a, b file) answer {
	key := func(f file) [5]int {
		s := f.pix.Bounds().Size()
		k := [5]int{s.X * s.Y, 1, 0, 0, len(f.data)}
		if _, ok := f.pix.(*image.Gray); ok {
			k[1] = 0
		}
		if f.codec == "png" {
			k[2] = 1
		} else {
			k[3] = -quantSum(f.data)
		}
		return k
	}
	ka, kb := key(a), key(b)
	switch slices.Compare(ka[:], kb[:]) {
	case 1:
		return answer{0, ""}
	case -1:
		return answer{1, ""}
	}
	return answer{-1, ""}
}

// quantSum adds the entries of every 8-bit quantisation table of a JPEG.
func quantSum(data []byte) int {
	sum := 0
	for i := 2; i+4 <= len(data) && data[i] == 0xff && data[i+1] != 0xda; {
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		if n < 2 || i+2+n > len(data) {
			break
		}
		if data[i+1] == 0xdb {
			for t := data[i+4 : i+2+n]; len(t) >= 65; t = t[65:] {
				for _, v := range t[1:65] {
					sum += int(v)
				}
			}
		}
		i += 2 + n
	}
	return sum
}

type tally struct{ right, wrong, unsure int }

func (t *tally) add(truth kind, swapped bool, best int) {
	if swapped && best >= 0 {
		best = 1 - best
	}
	switch {
	case truth == noWinner && best < 0:
		t.right++
	case truth == noWinner:
		t.wrong++
	case best == 0:
		t.right++
	case best == 1:
		t.wrong++
	default:
		t.unsure++
	}
}

func runBench(dir, set string, detail bool, out io.Writer) error {
	paths, err := filepath.Glob(filepath.Join(dir, set, "*.png"))
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no pictures in %s", filepath.Join(dir, set))
	}
	judges := []scorer{pixels{quality.Pixels{}}, declared{}}
	var names []string
	counts := map[string]*[2]tally{}
	alarms := struct{ n, unfit, lattice, repeated, soft int }{}
	for i, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			return err
		}
		// False alarms: what the measurements claim of an untouched original.
		m := quality.Measure(img)
		alarms.n++
		switch {
		case m.Unfit != "":
			alarms.unfit++
		default:
			if m.Quantisation.Detected {
				alarms.lattice++
			}
			if m.Repeated >= 0.2 {
				alarms.repeated++
			}
			if m.HighDetail < 0.04 {
				alarms.soft++
			}
		}
		for _, t := range trials(img) {
			c := counts[t.name]
			if c == nil {
				c = &[2]tally{}
				counts[t.name] = c
				names = append(names, t.name)
			}
			// Alternate the order so that position says nothing.
			swapped := i%2 == 1
			a, b := t.first, t.more
			if swapped {
				a, b = b, a
			}
			for j, judge := range judges {
				ans := judge.score(a, b)
				before := c[j].wrong
				c[j].add(t.truth, swapped, ans.best)
				if detail && j == 0 {
					verdict := "right"
					switch {
					case c[j].wrong > before:
						verdict = "WRONG"
					case ans.best < 0 && t.truth == firstBetter:
						verdict = "unsure"
					}
					fmt.Fprintf(out, "  %s %s [%s] (swapped=%v) %s\n", filepath.Base(path), t.name, verdict, swapped, ans.detail)
				}
			}
		}
		fmt.Fprintf(os.Stderr, "%d/%d\n", i+1, len(paths))
	}
	fmt.Fprintf(out, "set %s, %d originals\n\n", set, len(paths))
	fmt.Fprintf(out, "| case | wrong | uncertain | right | baseline wrong | baseline uncertain | baseline right |\n|---|---|---|---|---|---|---|\n")
	var total [2]tally
	for _, n := range names {
		c := counts[n]
		for j := range total {
			total[j].right += c[j].right
			total[j].wrong += c[j].wrong
			total[j].unsure += c[j].unsure
		}
		row(out, n, c)
	}
	row(out, "all", &total)
	fmt.Fprintf(out, "\nuntouched originals: %d; unfit %d, compression seen %d, repeated lines %d, high detail under 0.04 %d\n",
		alarms.n, alarms.unfit, alarms.lattice, alarms.repeated, alarms.soft)
	return nil
}

func row(out io.Writer, name string, c *[2]tally) {
	fmt.Fprintf(out, "| %s | %d | %d | %d | %d | %d | %d |\n", name, c[0].wrong, c[0].unsure, c[0].right, c[1].wrong, c[1].unsure, c[1].right)
}
