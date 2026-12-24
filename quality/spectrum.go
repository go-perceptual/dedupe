package quality

import (
	"math"
	"slices"

	"github.com/go-fft/fft"
)

// The mean power spectrum of the lines of a picture.
//
// Enlarging a picture by interpolation cannot create frequencies above the
// Nyquist frequency of the source, and blurring or reducing and enlarging
// again removes the high ones. Gallagher (2005) and Mahdian and Saic (2008)
// detect the interpolation by the periodicity it leaves in the variance of
// derivatives (see Dalgaard, Mosquera and Pérez-González, "On the role of
// differentiation for resampling detection"). That periodicity does not say
// which of two members holds more detail; the amount of power left does.

const (
	segment = 256
	bins    = segment / 2
	// minSpread is the standard deviation under which a segment is flat and
	// says nothing about detail.
	minSpread = 3
)

// spectrum returns the mean power of each frequency k/segment cycles per
// pixel, k in [0, bins], or nil when no segment has content.
func spectrum(tiles []plane) []float64 {
	power := make([]float64, bins+1)
	window := fft.Hann(segment)
	plan := fft.NewRealPlan(segment)
	in := make([]float64, segment)
	out := make([]complex128, bins+1)
	count := 0
	add := func(line []uint8, step int) {
		var sum, sq float64
		for i := range segment {
			v := float64(line[i*step])
			in[i] = v
			sum += v
			sq += v * v
		}
		mean := sum / segment
		if sq/segment-mean*mean < minSpread*minSpread {
			return
		}
		for i := range in {
			in[i] = (in[i] - mean) * window[i]
		}
		plan.RFFT(out, in)
		for k, c := range out {
			power[k] += real(c)*real(c) + imag(c)*imag(c)
		}
		count++
	}
	for _, t := range tiles {
		// Every fourth line is enough, and bounds the work.
		if t.w >= segment {
			for y := 0; y < t.h; y += 4 {
				for x := 0; x+segment <= t.w; x += segment {
					add(t.pix[y*t.w+x:], 1)
				}
			}
		}
		if t.h >= segment {
			for x := 0; x < t.w; x += 4 {
				for y := 0; y+segment <= t.h; y += segment {
					add(t.pix[y*t.w+x:], t.w)
				}
			}
		}
	}
	if count == 0 {
		return nil
	}
	for k := range power {
		power[k] /= float64(count)
	}
	return power
}

// band is the mean of power × f² over [lo, hi] cycles per pixel. The factor
// f² flattens the fall of the spectrum of a natural picture.
func band(power []float64, lo, hi float64) float64 {
	var sum float64
	n := 0
	for k := int(math.Ceil(lo * segment)); k <= bins && float64(k) <= hi*segment; k++ {
		f := float64(k) / segment
		sum += power[k] * f * f
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// reference is the level of the low frequencies, against which the higher
// ones are read. The median ignores isolated periodic patterns.
func reference(power []float64) float64 {
	var v []float64
	for k := segment * 3 / 100; k <= segment/10; k++ {
		f := float64(k) / segment
		v = append(v, power[k]*f*f)
	}
	slices.Sort(v)
	return v[len(v)/2]
}
