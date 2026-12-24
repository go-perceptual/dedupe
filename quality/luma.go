package quality

import (
	"image"
	"image/color"
	"math"
)

// A large picture is not read in full: tilesPerSide × tilesPerSide tiles of
// tileSide pixels are taken at fixed positions, so the same file always gives
// the same numbers. Tile origins are multiples of 8, which keeps the phase of
// a JPEG block grid.
const (
	wholeLimit   = 3 << 19 // 1.5 Mpx: up to here the whole picture is one tile
	tileSide     = 384
	tilesPerSide = 3
	// thumbSide is the side of the thumbnail that tells whether two files
	// show the same picture.
	thumbSide = 32
)

type plane struct {
	w, h int
	pix  []uint8
}

// lumaAt returns a reader of the 8-bit luma of img, with the JFIF weights a
// JPEG encoder uses. A decoded JPEG gives its own luma samples.
func lumaAt(img image.Image) func(x, y int) uint8 {
	switch m := img.(type) {
	case *image.YCbCr:
		return func(x, y int) uint8 { return m.Y[m.YOffset(x, y)] }
	case *image.Gray:
		return func(x, y int) uint8 { return m.Pix[m.PixOffset(x, y)] }
	case *image.RGBA:
		return func(x, y int) uint8 {
			i := m.PixOffset(x, y)
			yy, _, _ := color.RGBToYCbCr(m.Pix[i], m.Pix[i+1], m.Pix[i+2])
			return yy
		}
	}
	return func(x, y int) uint8 {
		r, g, b, _ := img.At(x, y).RGBA()
		yy, _, _ := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(b>>8))
		return yy
	}
}

func cut(at func(x, y int) uint8, x0, y0, w, h int) plane {
	p := plane{w: w, h: h, pix: make([]uint8, w*h)}
	for y := range h {
		for x := range w {
			p.pix[y*w+x] = at(x0+x, y0+y)
		}
	}
	return p
}

// sample returns the tiles of a picture, and whether parts were left out.
func sample(img image.Image) (tiles []plane, sampled bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	at := lumaAt(img)
	if w <= wholeLimit/max(h, 1) {
		return []plane{cut(at, b.Min.X, b.Min.Y, w, h)}, false
	}
	tw, th := min(w, tileSide), min(h, tileSide)
	for j := range tilesPerSide {
		for i := range tilesPerSide {
			x := ((w - tw) * i / (tilesPerSide - 1)) &^ 7
			y := ((h - th) * j / (tilesPerSide - 1)) &^ 7
			tiles = append(tiles, cut(at, b.Min.X+x, b.Min.Y+y, tw, th))
		}
	}
	return tiles, true
}

// thumbnail averages the picture into thumbSide × thumbSide cells, reading at
// most 8 × 8 points of each cell.
func thumbnail(img image.Image) []float64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	at := lumaAt(img)
	t := make([]float64, thumbSide*thumbSide)
	const points = 8 * thumbSide
	for j := range points {
		y := b.Min.Y + int((int64(j)*2+1)*int64(h)/(2*points))
		for i := range points {
			x := b.Min.X + int((int64(i)*2+1)*int64(w)/(2*points))
			t[j/8*thumbSide+i/8] += float64(at(x, y)) / 64
		}
	}
	return t
}

func correlation(a, b []float64) float64 {
	var ma, mb float64
	for i := range a {
		ma += a[i]
		mb += b[i]
	}
	ma /= float64(len(a))
	mb /= float64(len(b))
	var ab, aa, bb float64
	for i := range a {
		x, y := a[i]-ma, b[i]-mb
		ab += x * y
		aa += x * x
		bb += y * y
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return ab / math.Sqrt(aa*bb)
}

// content describes what kind of picture the tiles hold.
type content struct {
	mean, deviation float64
	// common is the fraction of pixels taken by the eight most frequent luma
	// values, and flat the fraction of 8×8 blocks of a single value.
	common, flat float64
}

func describe(tiles []plane) content {
	var hist [256]int
	var blocks, flat int
	for _, t := range tiles {
		for _, v := range t.pix {
			hist[v]++
		}
		for y := 0; y+8 <= t.h; y += 8 {
			for x := 0; x+8 <= t.w; x += 8 {
				blocks++
				if uniform(t, x, y) {
					flat++
				}
			}
		}
	}
	var n, sum, sq float64
	for v, c := range hist {
		n += float64(c)
		sum += float64(v) * float64(c)
		sq += float64(v) * float64(v) * float64(c)
	}
	var c content
	if n == 0 {
		return c
	}
	c.mean = sum / n
	c.deviation = math.Sqrt(max(0, sq/n-c.mean*c.mean))
	var top [8]int
	for _, v := range hist {
		for i := range top {
			if v > top[i] {
				v, top[i] = top[i], v
			}
		}
	}
	for _, v := range top {
		c.common += float64(v) / n
	}
	if blocks > 0 {
		c.flat = float64(flat) / float64(blocks)
	}
	return c
}

func uniform(t plane, x, y int) bool {
	first := t.pix[y*t.w+x]
	for j := range 8 {
		for _, v := range t.pix[(y+j)*t.w+x:][:8] {
			if v != first {
				return false
			}
		}
	}
	return true
}

// repeated is the fraction of neighbouring lines (columns and rows) that are
// copies of each other, or nearly so after a lossy save, which enlargement by
// repetition of pixels leaves: their difference is far under that of the lines
// around them.
func repeated(tiles []plane) float64 {
	var n, same int
	// count looks at the mean differences d between successive lines.
	count := func(d []float64) {
		for i := range d {
			window := d[max(0, i-3):min(len(d), i+4)]
			var around float64
			for _, v := range window {
				around += v
			}
			around /= float64(len(window))
			if around == 0 {
				continue // a uniform area
			}
			n++
			if d[i] < copyRatio*around {
				same++
			}
		}
	}
	for _, t := range tiles {
		cols := make([]float64, max(0, t.w-1))
		rows := make([]float64, max(0, t.h-1))
		for y := range t.h {
			line := t.pix[y*t.w:][:t.w]
			for x := range cols {
				cols[x] += float64(absDiff(line[x+1], line[x])) / float64(t.h)
			}
			if y < len(rows) {
				for x, v := range line {
					rows[y] += float64(absDiff(t.pix[(y+1)*t.w+x], v)) / float64(t.w)
				}
			}
		}
		count(cols)
		count(rows)
	}
	if n == 0 {
		return 0
	}
	return float64(same) / float64(n)
}

// copyRatio is the difference, as a fraction of that of the surrounding lines,
// under which two lines are copies.
const copyRatio = 0.45

func absDiff(a, b uint8) uint8 { return max(a, b) - min(a, b) }
