package quality

import "image"

// Why a picture cannot be judged.
const (
	UnfitTiny      = "tiny"
	UnfitFlat      = "flat"
	UnfitDark      = "dark"
	UnfitSynthetic = "synthetic" // screenshot, drawing, line art
)

const (
	minSide      = segment // the spectrum needs a whole segment
	minDeviation = 12
	minMean      = 35
	maxCommon    = 0.40
	maxFlat      = 0.35
)

// Measurements are what the pixels of one picture show. They are estimates.
type Measurements struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	// Sampled says that the picture is large and only fixed tiles were read.
	Sampled bool `json:"sampled,omitempty"`
	// Unfit, when not empty, says why this kind of picture cannot be judged.
	Unfit        string       `json:"unfit,omitempty"`
	Quantisation Quantisation `json:"quantisation"`
	Grid         Grid         `json:"grid"`
	// Repeated is the fraction of lines that exactly copy their neighbour, as
	// enlargement by repetition of pixels leaves.
	Repeated float64 `json:"repeated"`
	// HighDetail is the power left between 0.25 and 0.45 cycles per pixel
	// against that of the low frequencies, both weighted by f². Near 0 means
	// no fine detail: enlarged, blurred, or soft as taken.
	HighDetail float64 `json:"highDetail"`

	spectrum []float64
	thumb    []float64
	profiles [][]float64
}

// Measure reads one picture. Its work and memory do not grow with the size of
// the picture beyond wholeLimit pixels.
func Measure(img image.Image) Measurements {
	b := img.Bounds()
	m := Measurements{Width: b.Dx(), Height: b.Dy()}
	if min(m.Width, m.Height) < minSide {
		m.Unfit = UnfitTiny
		return m
	}
	tiles, sampled := sample(img)
	m.Sampled = sampled
	m.thumb = thumbnail(img)
	c := describe(tiles)
	switch {
	case c.deviation < minDeviation:
		m.Unfit = UnfitFlat
	case c.mean < minMean:
		m.Unfit = UnfitDark
	case c.common > maxCommon || c.flat > maxFlat:
		m.Unfit = UnfitSynthetic
	}
	if m.Unfit != "" {
		return m
	}
	m.Quantisation = quantisation(tiles)
	m.Grid = grid(tiles)
	m.Repeated = repeated(tiles)
	m.profiles = differences(tiles)
	m.spectrum = spectrum(tiles)
	if m.spectrum == nil {
		m.Unfit = UnfitFlat
		return m
	}
	if ref := reference(m.spectrum); ref > 0 {
		m.HighDetail = band(m.spectrum, 0.25, 0.45) / ref
	}
	return m
}
