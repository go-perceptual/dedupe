package quality

import (
	"math"
	"math/cmplx"
	"slices"
)

// The periodicity that enlargement leaves.
//
// Interpolating a picture by a factor s gives samples whose differences with
// their neighbours vary periodically along a line, with 1/s cycles per pixel,
// because the weight each source sample gets depends on where the new sample
// falls between two of them. Differentiating before looking for that period is
// the subject of Dalgaard, Mosquera and Pérez-González, "On the role of
// differentiation for resampling detection", which describes the detectors of
// Gallagher (2005) and of Mahdian and Saic (2008). The first difference is
// taken here. Between two members of a group the factor to look for is known,
// the ratio of their widths, so one frequency is examined.

const (
	// stepCap keeps a few hard edges from deciding.
	stepCap = 24
	// floorFrom and floorTo are the distances, in periods over the profile, of
	// the frequencies that give the level around the one examined.
	floorFrom = 3
	floorTo   = 24
)

// differences returns, for every tile and each of the two directions, the sum
// at each position of the absolute differences between neighbouring samples.
// The last difference of a line is left out.
func differences(tiles []plane) (profiles [][]float64) {
	for _, t := range tiles {
		if t.w < 3 || t.h < 3 {
			continue
		}
		cols := make([]float64, t.w-2)
		rows := make([]float64, t.h-2)
		for y := range t.h {
			line := t.pix[y*t.w:][:t.w]
			for x := range cols {
				v := int(line[x]) - int(line[x+1])
				cols[x] += float64(min(stepCap, max(v, -v)))
			}
			if y >= len(rows) {
				continue
			}
			for x, a := range line {
				v := int(a) - int(t.pix[(y+1)*t.w+x])
				rows[y] += float64(min(stepCap, max(v, -v)))
			}
		}
		profiles = append(profiles, cols, rows)
	}
	return profiles
}

// amplitude is the magnitude of the windowed Fourier transform of v, its mean
// removed, at f cycles per sample.
func amplitude(v []float64, mean, f float64) float64 {
	var sum complex128
	step := cmplx.Exp(complex(0, -2*math.Pi*f))
	turn := complex(1, 0)
	n := float64(len(v))
	for i, x := range v {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/n)
		sum += complex((x-mean)*w, 0) * turn
		turn *= step
	}
	return cmplx.Abs(sum)
}

// block is the side of the transform blocks of JPEG.
const block = 8

// withoutBoundary returns v with the block boundaries of an earlier
// compression taken out. They stand at one position in eight, so at a multiple
// of an eighth of a cycle they would pass for an enlargement. Only the phase
// that departs most from its peers is moved, which leaves a true periodicity
// standing: its other phases still carry it.
func withoutBoundary(v []float64, f float64) []float64 {
	k := int(math.Round(f * block))
	if k == 0 || math.Abs(f*block-float64(k)) > 0.1 {
		return v
	}
	// every is the period, in samples, of a wave of k eighths of a cycle.
	every := block
	for every > 2 && k%2 == 0 {
		every, k = every/2, k/2
	}
	var sum, n [block]float64
	for i, x := range v {
		sum[i%block] += x
		n[i%block]++
	}
	var worst int
	var excess float64
	for i := range block {
		var peers, count float64
		for j := range block {
			if j != i && (every == block || (j-i)%every == 0) {
				peers += sum[j] / n[j]
				count++
			}
		}
		if d := sum[i]/n[i] - peers/count; math.Abs(d) > math.Abs(excess) {
			worst, excess = i, d
		}
	}
	out := slices.Clone(v)
	for i := worst; i < len(out); i += block {
		out[i] -= excess
	}
	return out
}

// periodicity is how far the difference profiles stand out at the frequency an
// enlargement from ratio times the width would leave, against the frequencies
// around it: about 1 when there is nothing, several when there is.
func periodicity(profiles [][]float64, ratio float64) float64 {
	f := ratio - math.Floor(ratio)
	f = min(f, 1-f)
	var found []float64
	for _, v := range profiles {
		if len(v) < 4*floorTo {
			continue
		}
		v = withoutBoundary(v, f)
		var mean float64
		for _, x := range v {
			mean += x
		}
		mean /= float64(len(v))
		var around []float64
		for k := floorFrom; k <= floorTo; k++ {
			d := float64(k) / float64(len(v))
			for _, g := range []float64{f - d, f + d} {
				if g > 0 && g <= 0.5 {
					around = append(around, amplitude(v, mean, g))
				}
			}
		}
		if len(around) == 0 {
			continue // too close to the mean itself to be told
		}
		slices.Sort(around)
		level := around[len(around)/2]
		if level == 0 {
			continue
		}
		// The ratio of two widths is not exact to the pixel.
		best := 0.0
		for _, o := range []float64{-0.5, 0, 0.5} {
			best = max(best, amplitude(v, mean, f+o/float64(len(v))))
		}
		found = append(found, best/level)
	}
	if len(found) == 0 {
		return 0
	}
	slices.Sort(found)
	return (found[(len(found)-1)/2] + found[len(found)/2]) / 2
}
