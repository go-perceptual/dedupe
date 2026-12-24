package quality

import (
	"math"
	"slices"
)

// The traces of an 8×8 block codec in decoded pixels.
//
// A JPEG luma block is stored as DCT coefficients divided by a step and
// rounded (https://en.wikipedia.org/wiki/JPEG). Decoding multiplies back, so
// the DCT of a decoded block, taken on the same grid, gives values close to
// multiples of the step, up to the rounding of the pixels. Fan and de Queiroz,
// "Identification of bitmap compression history: JPEG detection and quantizer
// estimation", IEEE Trans. Image Processing 12(2), 2003, estimate the steps by
// maximum likelihood. Here the lattice is found with a simpler statistic of
// the same histograms: for a candidate step q, the mean of cos(2πc/q) over the
// coefficients c with |c| ≥ q/2. It is near 1 when they sit on multiples of q.
// Without quantisation it is not positive for a distribution that decreases
// away from zero.
//
// A second save in a finer quantisation spreads each multiple of the first
// step by at most half the second one, so the first step stays visible: the
// largest step that explains the coefficients is the one kept.

const (
	maxStep = 80
	// minCount is how many coefficients away from zero a step needs.
	minCount = 40
	// minScore is the statistic a step must reach: above four times the
	// spread of the mean of minCount cosines of uniform phase (0.11).
	minScore = 0.45
	// minPositions is how many of the frequencies must show a lattice.
	minPositions = 4
	// scanBlocks and fullBlocks bound the blocks read to choose the grid
	// offset among the 64, then to estimate the steps at it.
	scanBlocks = 250
	fullBlocks = 2500
)

// positions are the low frequencies looked at, as (row, column).
var positions = [...][2]int{
	{0, 1}, {1, 0}, {1, 1}, {0, 2}, {2, 0}, {1, 2}, {2, 1},
	{0, 3}, {3, 0}, {2, 2}, {1, 3}, {3, 1}, {0, 4}, {4, 0},
}

// baseSteps are the values of the example luminance table of the JPEG
// standard (ITU-T T.81, table K.1) at positions.
var baseSteps = [len(positions)]float64{11, 12, 12, 10, 14, 14, 13, 16, 14, 16, 19, 17, 24, 18}

var dctCos = func() (t [8][8]float64) {
	for u := range 8 {
		c := 0.5
		if u == 0 {
			c = 0.5 / math.Sqrt2
		}
		for x := range 8 {
			t[u][x] = c * math.Cos(float64(2*x+1)*float64(u)*math.Pi/16)
		}
	}
	return t
}()

// coefficients returns, for up to limit blocks on the grid of offset (ox, oy),
// the magnitude of the coefficient at each position. Blocks that are uniform
// or that touch black or white are left out: clipping moves them off the
// lattice.
func coefficients(tiles []plane, ox, oy, limit int) (out [len(positions)][]float64) {
	total := 0
	for _, t := range tiles {
		total += max(0, (t.w-ox)/8) * max(0, (t.h-oy)/8)
	}
	stride := max(1, total/limit)
	i := 0
	for _, t := range tiles {
		for y := oy; y+8 <= t.h; y += 8 {
			for x := ox; x+8 <= t.w; x += 8 {
				i++
				if i%stride != 0 {
					continue
				}
				clipped := false
				var rows [8][5]float64
				for j := range 8 {
					line := t.pix[(y+j)*t.w+x:][:8]
					for k, v := range line {
						clipped = clipped || v <= 1 || v >= 254
						for u := range 5 {
							rows[j][u] += dctCos[u][k] * float64(v)
						}
					}
				}
				if clipped || uniform(t, x, y) {
					continue
				}
				for p, pos := range positions {
					var c float64
					for j := range 8 {
						c += dctCos[pos[0]][j] * rows[j][pos[1]]
					}
					out[p] = append(out[p], math.Abs(c))
				}
			}
		}
	}
	return out
}

// latticeStep is the largest step that explains the magnitudes, with its
// score, or 0 when none does.
func latticeStep(values []float64) (int, float64) {
	// Quarters of a level are fine enough for steps of 2 and more.
	var hist [4*2048 + 1]int
	top := 0
	for _, v := range values {
		k := min(int(v*4+0.5), len(hist)-1)
		hist[k]++
		top = max(top, k)
	}
	for q := maxStep; q >= 2; q-- {
		var sum float64
		n := 0
		for k := 2 * q; k <= top; k++ {
			if hist[k] != 0 {
				sum += float64(hist[k]) * cosTable[q][k%(4*q)]
				n += hist[k]
			}
		}
		if n >= minCount && sum >= minScore*float64(n) {
			return q, sum / float64(n)
		}
	}
	return 0, 0
}

var cosTable = func() (t [maxStep + 1][]float64) {
	for q := 2; q <= maxStep; q++ {
		t[q] = make([]float64, 4*q)
		for k := range t[q] {
			t[q][k] = math.Cos(2 * math.Pi * float64(k) / float64(4*q))
		}
	}
	return t
}()

// Quantisation is what the DCT coefficients say of an earlier block
// quantisation of the luma.
type Quantisation struct {
	// Detected says that a lattice was found at enough frequencies.
	Detected bool `json:"detected"`
	// OffsetX and OffsetY place the grid: 0, 0 for a JPEG as saved, other
	// values after a crop.
	OffsetX int `json:"offsetX"`
	OffsetY int `json:"offsetY"`
	// Steps are the estimated steps at the low frequencies, 0 where unknown.
	Steps []int `json:"steps,omitempty"`
	// Level is the median ratio of the steps found to the example table of
	// the standard: 0.1 is very fine, 1 is coarse. 0 when not Detected.
	Level float64 `json:"level"`
	// Quality is Level read as an IJG quality, an indication only: other
	// encoders use other tables.
	Quality int `json:"quality,omitempty"`
}

func quantisationAt(tiles []plane, ox, oy, limit int) (Quantisation, float64) {
	values := coefficients(tiles, ox, oy, limit)
	q := Quantisation{OffsetX: ox, OffsetY: oy, Steps: make([]int, len(positions))}
	var ratios []float64
	var total float64
	for p := range positions {
		step, score := latticeStep(values[p])
		q.Steps[p] = step
		if step > 0 {
			ratios = append(ratios, float64(step)/baseSteps[p])
			total += score
		}
	}
	if len(ratios) >= minPositions {
		slices.Sort(ratios)
		q.Detected = true
		q.Level = (ratios[(len(ratios)-1)/2] + ratios[len(ratios)/2]) / 2
		scale := 100 * q.Level
		if scale <= 100 {
			q.Quality = int(math.Round((200 - scale) / 2))
		} else {
			q.Quality = int(math.Round(5000 / scale))
		}
	}
	return q, total
}

func quantisation(tiles []plane) Quantisation {
	bx, by, best := 0, 0, 0.0
	for oy := range 8 {
		for ox := range 8 {
			if _, score := quantisationAt(tiles, ox, oy, scanBlocks); score > best {
				bx, by, best = ox, oy, score
			}
		}
	}
	q, _ := quantisationAt(tiles, bx, by, fullBlocks)
	if !q.Detected {
		return Quantisation{}
	}
	return q
}

// Grid is the blockiness of the picture: how much the pixel differences across
// one column (and row) out of eight exceed those across the others, after the
// detection statistic of Fan and de Queiroz.
type Grid struct {
	OffsetX int `json:"offsetX"`
	OffsetY int `json:"offsetY"`
	// Strength is the excess at the strongest offset over the median of the
	// eight, as a fraction of it, averaged over the two directions.
	Strength float64 `json:"strength"`
}

func grid(tiles []plane) Grid {
	var cols, rows, ncols, nrows [8]float64
	// The cap keeps real edges from deciding.
	const limit = 12
	for _, t := range tiles {
		for y := range t.h {
			line := t.pix[y*t.w:][:t.w]
			for x := 1; x+2 < t.w; x++ {
				a, b, c, d := int(line[x-1]), int(line[x]), int(line[x+1]), int(line[x+2])
				v := min(limit, math.Abs(float64(2*(c-b)-(b-a)-(d-c)))/2)
				cols[(x+1)%8] += v
				ncols[(x+1)%8]++
			}
		}
		for y := 1; y+2 < t.h; y++ {
			for x := range t.w {
				a, b := int(t.pix[(y-1)*t.w+x]), int(t.pix[y*t.w+x])
				c, d := int(t.pix[(y+1)*t.w+x]), int(t.pix[(y+2)*t.w+x])
				v := min(limit, math.Abs(float64(2*(c-b)-(b-a)-(d-c)))/2)
				rows[(y+1)%8] += v
				nrows[(y+1)%8]++
			}
		}
	}
	peak := func(sum, n [8]float64) (int, float64) {
		var mean [8]float64
		at := 0
		for i := range mean {
			mean[i] = sum[i] / max(1, n[i])
			if mean[i] > mean[at] {
				at = i
			}
		}
		sorted := mean
		slices.Sort(sorted[:])
		median := (sorted[3] + sorted[4]) / 2
		if median == 0 {
			return at, 0
		}
		return at, mean[at]/median - 1
	}
	x, sx := peak(cols, ncols)
	y, sy := peak(rows, nrows)
	return Grid{OffsetX: x, OffsetY: y, Strength: (sx + sy) / 2}
}
