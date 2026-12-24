package quality

import (
	"fmt"
	"image"
)

// Judge says which of several versions of one picture looks best. Another
// scorer, a learned one for instance, is plugged in through it.
type Judge interface {
	Judge(pictures []image.Image) Verdict
}

// Pixels judges from the decoded pixels with the estimators of this package.
type Pixels struct{}

// Judge implements [Judge].
func (Pixels) Judge(pictures []image.Image) Verdict {
	m := make([]Measurements, len(pictures))
	for i, p := range pictures {
		m[i] = Measure(p)
	}
	return Compare(m)
}

// Verdict is an estimate, never a proof. Nothing should be deleted on it
// without a look.
type Verdict struct {
	// Best is the index of the picture judged best, or -1 when Uncertain or
	// Equivalent.
	Best int `json:"best"`
	// Uncertain says that the evidence does not decide.
	Uncertain bool `json:"uncertain,omitempty"`
	// Equivalent says that no difference that matters was measured.
	Equivalent   bool           `json:"equivalent,omitempty"`
	Reason       string         `json:"reason"`
	Caveats      []string       `json:"caveats,omitempty"`
	Measurements []Measurements `json:"measurements"`
}

// MaxGroup bounds the pictures one call compares.
const MaxGroup = 64

const (
	// sameScene is the correlation of thumbnails under which two files are
	// not taken for versions of one picture.
	sameScene = 0.95
	// sameShape is how much the aspect ratios may differ.
	sameShape = 0.04

	// sameSize is the ratio of widths above which two pictures are compared
	// frequency by frequency.
	sameSize = 0.93
	// lostDetail is the HighDetail under which a picture has lost fine detail,
	// if another of its size has lossRatio times more.
	lostDetail = 0.10
	lossRatio  = 3.0
	// richer is the ratio of HighDetail from which a difference of high
	// frequencies must be explained, and tooRich from which compression of the
	// other cannot explain it.
	richer  = 1.5
	tooRich = 2.5
	// The band of the larger picture just above the Nyquist frequency of the
	// smaller one is compared with the band just below it. Real detail goes on
	// across that frequency; interpolation leaves a step there. Over realStep,
	// with at least newDetail above the limit, the larger picture holds detail
	// of its own; under enlargedStep, with at most oldDetail above the limit
	// and the periodicity of interpolation, it was enlarged.
	realStep     = 0.65
	enlargedStep = 0.42
	newDetail    = 0.12
	oldDetail    = 0.6
	// peakSeen is the periodicity an enlargement shows; over peakDoubt it is
	// strong enough to contradict a spectrum that goes on (repeated pixels
	// recompressed, or the blocks of a strong compression).
	peakSeen  = 2.0
	peakDoubt = 8.0
	// enlargedRepeats is the fraction of repeated lines that only an
	// enlargement by repetition leaves.
	enlargedRepeats = 0.2

	// levelRatio is how much coarser a quantisation must be to count, and
	// visibleLevel how coarse to count against a picture that shows none
	// (about IJG quality 93).
	levelRatio   = 1.35
	visibleLevel = 0.14
)

// evidence is what one measurement says of a pair: +1 for the first picture,
// -1 for the second.
type evidence struct {
	side   int
	reason string
}

func dimensions(m Measurements) string { return fmt.Sprintf("%d×%d", m.Width, m.Height) }

// doubt is why the spectra decide nothing. richer is the side that holds more
// high frequencies, when that is the reason, and by how much.
type doubt struct {
	text   string
	richer int
	ratio  float64
}

// detailEvidence reads the spectra.
func detailEvidence(a, b Measurements) (e evidence, unclear doubt) {
	if a.Width < b.Width {
		e, unclear = detailEvidence(b, a)
		e.side, unclear.richer = -e.side, -unclear.richer
		return e, unclear
	}
	// a is now the wider one.
	ratio := float64(b.Width) / float64(a.Width)
	if ratio >= sameSize {
		ra, rb := a.Repeated >= enlargedRepeats, b.Repeated >= enlargedRepeats
		switch {
		case rb && !ra:
			return evidence{1, "the other repeats whole lines of pixels, as an enlargement does"}, doubt{}
		case ra && !rb:
			return evidence{-1, "the other repeats whole lines of pixels, as an enlargement does"}, doubt{}
		}
		hi, lo, side := a.HighDetail, b.HighDetail, 1
		if lo > hi {
			hi, lo, side = lo, hi, -1
		}
		switch {
		case hi >= lossRatio*lo && lo < lostDetail:
			return evidence{side, fmt.Sprintf("more fine detail (%.3f vs %.3f); the other has lost its own", hi, lo)}, doubt{}
		case hi >= richer*lo:
			return evidence{}, doubt{"one holds more high frequencies, which sharpening, noise or grain also make", side, hi / max(lo, 1e-9)}
		}
		return evidence{}, doubt{}
	}
	if a.Repeated >= enlargedRepeats {
		return evidence{-1, "the larger one repeats whole lines of pixels, as an enlargement does"}, doubt{}
	}
	lo, hi := 0.5*ratio*1.08, min(0.47, 0.5*ratio*1.6)
	if lo >= 0.43 {
		return evidence{}, doubt{text: "sizes too close to tell an enlargement"}
	}
	ref := reference(a.spectrum)
	if ref <= 0 {
		return evidence{}, doubt{text: "no low-frequency content"}
	}
	beyond := band(a.spectrum, lo, hi) / ref
	below := band(a.spectrum, 0.25*ratio, 0.45*ratio) / ref
	peak := periodicity(a.profiles, ratio)
	step := 0.0
	if below > 0 {
		step = beyond / below
	}
	switch {
	case step >= realStep && beyond >= newDetail && peak < peakDoubt:
		return evidence{1, fmt.Sprintf("%s holds detail that %s cannot (%.3f above its limit)", dimensions(a), dimensions(b), beyond)}, doubt{}
	case step < enlargedStep && beyond <= oldDetail && peak >= peakSeen:
		return evidence{-1, fmt.Sprintf("%s holds no more detail than %s: its spectrum drops at that limit and repeats as interpolation does: enlarged", dimensions(a), dimensions(b))}, doubt{}
	}
	return evidence{}, doubt{text: "cannot tell whether the larger picture was enlarged"}
}

// compressionEvidence reads the quantisation left by block codecs.
func compressionEvidence(a, b Measurements) evidence {
	qa, qb := a.Quantisation, b.Quantisation
	describe := func(q Quantisation) string {
		return fmt.Sprintf("quantisation level %.2f, about IJG quality %d", q.Level, q.Quality)
	}
	// A picture without a visible lattice was either never compressed, or
	// resized or filtered since. Only at the same size can it be taken for
	// cleaner, and then the detail evidence speaks of the filtering.
	same := min(a.Width, b.Width) >= int(sameSize*float64(max(a.Width, b.Width)))
	switch {
	case qa.Detected && qb.Detected:
		switch {
		case qb.Level >= levelRatio*qa.Level:
			return evidence{1, "less compressed: " + describe(qa) + " against " + describe(qb)}
		case qa.Level >= levelRatio*qb.Level:
			return evidence{-1, "less compressed: " + describe(qb) + " against " + describe(qa)}
		}
	case qb.Detected && qb.Level >= visibleLevel && (same || a.Width > b.Width):
		return evidence{1, "no trace of compression where the other has " + describe(qb)}
	case qa.Detected && qa.Level >= visibleLevel && (same || b.Width > a.Width):
		return evidence{-1, "no trace of compression where the other has " + describe(qa)}
	}
	return evidence{}
}

// pair compares two pictures: side +1 for a, -1 for b, 0 with equivalent or
// an explanation of the doubt.
func pair(a, b Measurements) (side int, equivalent bool, reason string) {
	for _, m := range []Measurements{a, b} {
		if m.Unfit != "" {
			return 0, false, "a picture is " + m.Unfit + ": the estimators do not apply"
		}
	}
	sa := float64(a.Width) / float64(a.Height)
	sb := float64(b.Width) / float64(b.Height)
	if sa > sb*(1+sameShape) || sb > sa*(1+sameShape) || correlation(a.thumb, b.thumb) < sameScene {
		return 0, false, "the files do not look like versions of one picture"
	}
	d, unclear := detailEvidence(a, b)
	c := compressionEvidence(a, b)
	// Compression removes high frequencies, so the less compressed picture
	// holding more of them confirms it. With a lattice in one picture only,
	// added noise would look the same: then the excess must stay moderate.
	explained := c.side != 0 && unclear.richer == c.side &&
		(a.Quantisation.Detected && b.Quantisation.Detected || unclear.ratio < tooRich)
	switch {
	case d.side != 0 && c.side != 0 && d.side != c.side:
		return 0, false, "conflicting evidence: " + d.reason + "; and " + c.reason
	case d.side != 0:
		return d.side, false, d.reason
	case c.side != 0 && (unclear.text == "" || explained):
		return c.side, false, c.reason
	case c.side != 0:
		return 0, false, c.reason + "; but " + unclear.text
	case unclear.text != "":
		return 0, false, unclear.text
	}
	if a.Width == b.Width && a.Height == b.Height && a.Quantisation.Detected == b.Quantisation.Detected {
		return 0, true, "no difference that matters was measured"
	}
	return 0, false, "nothing measured separates them"
}

// Compare judges a group from the measurements of its members.
func Compare(members []Measurements) Verdict {
	v := Verdict{Best: -1, Measurements: members}
	v.Caveats = []string{"an estimate from the pixels, not a proof"}
	for _, m := range members {
		if m.Sampled {
			v.Caveats = append(v.Caveats, "large pictures were judged on fixed samples of their area")
			break
		}
	}
	switch {
	case len(members) < 2:
		v.Uncertain, v.Reason = true, "nothing to compare"
		return v
	case len(members) > MaxGroup:
		v.Uncertain, v.Reason = true, fmt.Sprintf("more than %d pictures", MaxGroup)
		return v
	}
	// Keep the current best, then require it to beat or equal every other.
	best := 0
	for i := 1; i < len(members); i++ {
		if side, _, _ := pair(members[best], members[i]); side < 0 {
			best = i
		}
	}
	beaten := 0
	for i := range members {
		if i == best {
			continue
		}
		side, equivalent, reason := pair(members[best], members[i])
		switch {
		case side > 0:
			beaten++
			v.Reason = reason
		case side == 0 && equivalent:
		default:
			v.Uncertain, v.Reason = true, reason
			return v
		}
	}
	if beaten == 0 {
		v.Equivalent, v.Reason = true, "no difference that matters was measured"
		return v
	}
	v.Best = best
	return v
}
