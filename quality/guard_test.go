package quality

import (
	"image"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// noPanic turns a panic into an ordinary failure.
func noPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Error("panic:", r)
		}
	}()
	f()
}

// noise is a plane of independent values within spread of level.
func noise(w, h int, level, spread int) plane {
	r := rand.New(rand.NewPCG(3, 5))
	p := plane{w: w, h: h, pix: make([]uint8, w*h)}
	for i := range p.pix {
		p.pix[i] = uint8(level - spread + r.IntN(2*spread+1))
	}
	return p
}

func TestDegenerateInputs(t *testing.T) {
	constant := plane{w: 16, h: 16, pix: make([]uint8, 16*16)}
	if g := grid([]plane{constant}); g.Strength != 0 {
		t.Errorf("grid of a constant: %v", g.Strength)
	}
	if r := repeated([]plane{constant}); r != 0 {
		t.Errorf("repeated lines of a constant: %v", r)
	}
	if c := describe(nil); c != (content{}) {
		t.Errorf("content of nothing: %+v", c)
	}
	if c := correlation([]float64{1, 1, 1}, []float64{1, 2, 3}); c != 0 {
		t.Errorf("correlation with a constant: %v", c)
	}
	if s := spectrum(nil); s != nil {
		t.Errorf("spectrum of nothing: %d values", len(s))
	}
	if s := spectrum([]plane{noise(segment, 4, 128, 1)}); s != nil {
		t.Error("flat segments counted as content")
	}
	if b := band(make([]float64, bins+1), 0.3001, 0.3002); b != 0 {
		t.Errorf("an empty band: %v", b)
	}
	noPanic(t, func() {
		if p := periodicity(nil, 0.5); p != 0 {
			t.Errorf("periodicity of nothing: %v", p)
		}
	})
}

func TestNoLatticeIsZero(t *testing.T) {
	q := quantisation([]plane{noise(64, 64, 128, 40)})
	if !reflect.DeepEqual(q, Quantisation{}) {
		t.Errorf("no lattice, yet %+v", q)
	}
}

func TestSmallIsReadWhole(t *testing.T) {
	tiles, sampled := sample(image.NewGray(image.Rect(0, 0, 500, 400)))
	if sampled || len(tiles) != 1 || tiles[0].w != 500 || tiles[0].h != 400 {
		t.Errorf("%d tiles, sampled %v", len(tiles), sampled)
	}
}

func TestBoundaryOnlyNearEighths(t *testing.T) {
	v := make([]float64, 64)
	for i := range v {
		v[i] = 1
		if i%block == 3 {
			v[i] = 5
		}
	}
	for _, f := range []float64{0.01, 0.3} {
		if got := withoutBoundary(v, f); !slices.Equal(got, v) {
			t.Errorf("at %v cycles the profile changed", f)
		}
	}
	if got := withoutBoundary(v, 0.25); slices.Equal(got, v) {
		t.Error("at a quarter of a cycle the boundaries stayed")
	}
}

func TestUnfitIsNotMeasured(t *testing.T) {
	dark := image.NewRGBA(image.Rect(0, 0, side, side))
	for i, p := range photo(side, side, 8).Pix {
		dark.Pix[i] = max(p, 110) - 110
	}
	m := Measure(dark)
	if m.Unfit != UnfitDark || m.spectrum != nil || m.Grid != (Grid{}) || m.profiles != nil {
		t.Errorf("unfit %q was measured further: grid %+v", m.Unfit, m.Grid)
	}

	// Four quiet squares of different levels: the picture has contrast, but
	// no segment of a line has.
	quiet := image.NewGray(image.Rect(0, 0, 2*segment, 2*segment))
	r := rand.New(rand.NewPCG(1, 2))
	for y := range 2 * segment {
		for x := range 2 * segment {
			level := 50 + 50*(x/segment) + 100*(y/segment)
			quiet.Pix[quiet.PixOffset(x, y)] = uint8(level - 3 + r.IntN(7))
		}
	}
	noPanic(t, func() {
		if m := Measure(quiet); m.Unfit != UnfitFlat {
			t.Errorf("no content in any segment: unfit %q", m.Unfit)
		}
	})
}

// member is a picture as measurements, for the rules alone.
func member(width int, highDetail float64) Measurements {
	return Measurements{
		Width: width, Height: width, HighDetail: highDetail,
		thumb: []float64{1, 2, 3}, spectrum: make([]float64, bins+1),
	}
}

func TestPairReasons(t *testing.T) {
	a, b := member(1000, 0.2), member(1000, 0.2)
	wide := b
	wide.Height = 700
	other := b
	other.thumb = []float64{3, 1, 2}
	for name, m := range map[string]Measurements{"shape": wide, "scene": other} {
		if side, _, reason := pair(a, m); side != 0 || reason != "the files do not look like versions of one picture" {
			t.Errorf("%s: side %d, %s", name, side, reason)
		}
	}

	if _, u := detailEvidence(a, member(1000, 0.1)); u.richer != 1 || u.ratio != 2 || u.text == "" {
		t.Errorf("twice the high frequencies: %+v", u)
	}
	if _, u := detailEvidence(a, member(850, 0.2)); u.text != "sizes too close to tell an enlargement" {
		t.Errorf("sizes too close: %+v", u)
	}
	noPanic(t, func() {
		if _, u := detailEvidence(a, member(500, 0.2)); u.text != "no low-frequency content" {
			t.Errorf("empty spectrum: %+v", u)
		}
	})

	lattice := func(m Measurements, level float64) Measurements {
		m.Quantisation = Quantisation{Detected: true, Level: level}
		return m
	}
	repeats := member(1000, 0.2)
	repeats.Repeated = 0.5
	// The repeated lines speak for the first, the quantisation for the second.
	side, _, reason := pair(lattice(a, 1), lattice(repeats, 0.1))
	if side != 0 || !strings.HasPrefix(reason, "conflicting evidence: ") {
		t.Errorf("conflict: side %d, %s", side, reason)
	}
	// The less compressed picture has fewer high frequencies, unexplained.
	side, _, reason = pair(lattice(member(1000, 0.1), 0.1), lattice(a, 1))
	if side != 0 || !strings.HasPrefix(reason, "less compressed: ") || !strings.Contains(reason, "; but one holds more") {
		t.Errorf("unexplained excess: side %d, %s", side, reason)
	}
	side, equivalent, reason := pair(a, member(1000, 0.1))
	if side != 0 || equivalent || !strings.HasPrefix(reason, "one holds more") {
		t.Errorf("doubt alone: side %d, equivalent %v, %s", side, equivalent, reason)
	}
}

func TestGroupBounds(t *testing.T) {
	for _, c := range []struct {
		n      int
		reason string
	}{
		{0, "nothing to compare"},
		{1, "nothing to compare"},
		{MaxGroup + 1, "more than 64 pictures"},
	} {
		members := make([]Measurements, c.n)
		for i := range members {
			members[i] = member(1000, 0.2)
		}
		if v := Compare(members); !v.Uncertain || v.Equivalent || v.Reason != c.reason {
			t.Errorf("%d members: %+v", c.n, v.Reason)
		}
	}
}
