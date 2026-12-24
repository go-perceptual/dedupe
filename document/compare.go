package document

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/go-perceptual/dedupe/minhash"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// The defaults, and why, are in the README; TestTheMeasurementsBehindTheDefaults
// prints the scores they were chosen from.
const (
	// ShingleWords is the number of consecutive words in a shingle.
	ShingleWords = 3
	// ResemblanceThreshold is the Jaccard index at or above which two documents
	// are near duplicates.
	ResemblanceThreshold = 0.8
	// ContainmentThreshold is the share of one document's shingles found in
	// another at or above which the first is reported as contained in it.
	ContainmentThreshold = 0.9
	// MinShingles is the fewest distinct shingles a text may have and still be
	// compared.
	MinShingles = 30
	// sketchSize is the number of shingles sampled to find candidates, for a
	// standard error of at most 0.5/sqrt(128) = 0.045.
	sketchSize = 128
	// candidateMargin is how far below a threshold a sampled estimate may fall
	// and still be verified: more than four standard errors.
	candidateMargin = 0.2
)

// Tokens splits a text into the words that are compared: compatibility
// normalised (NFKC), case folded, punctuation and spacing dropped. A decimal or
// grouping mark between two digits stays inside its number.
func Tokens(text string) []string {
	text = strings.ReplaceAll(text, "\u00ad", "") // soft hyphen
	text = cases.Fold().String(norm.NFKC.String(text))
	r := []rune(text)
	word := func(i int) bool {
		c := r[i]
		if unicode.IsLetter(c) || unicode.IsDigit(c) || unicode.IsMark(c) {
			return true
		}
		return (c == '.' || c == ',') && i > 0 && i+1 < len(r) && unicode.IsDigit(r[i-1]) && unicode.IsDigit(r[i+1])
	}
	var out []string
	start := -1
	for i := range r {
		switch {
		case word(i):
			if start < 0 {
				start = i
			}
		case start >= 0:
			out = append(out, string(r[start:i]))
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, string(r[start:]))
	}
	return out
}

// Fingerprint is what is kept of one document to compare it.
type Fingerprint struct {
	shingles []uint64
	// figures are the distinct tokens that hold a digit, sorted.
	figures []string
}

// Analyze fingerprints a text. It returns false when the text is too short to
// be compared: below MinShingles distinct shingles.
func Analyze(text string) (Fingerprint, bool) {
	return analyze(Tokens(text), ShingleWords)
}

func analyze(tokens []string, k int) (Fingerprint, bool) {
	f := Fingerprint{shingles: minhash.Shingles(tokens, k)}
	for _, t := range tokens {
		if strings.ContainsFunc(t, unicode.IsDigit) {
			f.figures = append(f.figures, t)
		}
	}
	slices.Sort(f.figures)
	f.figures = slices.Compact(f.figures)
	return f, len(f.shingles) >= MinShingles
}

// replaced reports that each text has a figure the other lacks: an amount, a
// date or a number was changed, not merely added.
func replaced(a, b []string) bool {
	lacks := func(from, in []string) bool {
		return slices.ContainsFunc(from, func(s string) bool {
			_, ok := slices.BinarySearch(in, s)
			return !ok
		})
	}
	return lacks(a, b) && lacks(b, a)
}

// Thresholds says when two documents are reported.
type Thresholds struct {
	Resemblance, Containment float64
}

// Pair is two documents, by index, and how alike their texts are.
type Pair struct {
	// A and B index the fingerprints. In Matches.Contained, A is the part and B
	// the whole.
	A, B int
	// Resemblance is the Jaccard index of the two shingle sets; Containment the
	// share of A found in B.
	Resemblance, Containment float64
}

// Cluster is a set of near duplicates.
type Cluster struct {
	Members []int
	// Score is the LOWEST resemblance between two members.
	Score float64
}

// Matches is what Compare found.
type Matches struct {
	// Duplicates are the clusters of near duplicates.
	Duplicates []Cluster
	// Contained are the pairs where one document is an extract or an earlier
	// version of another without resembling it enough to be a duplicate.
	Contained []Pair
	// Differing are pairs that would have been one of the two above, except
	// that each has a figure the other lacks: two invoices from one template,
	// or a revision that changed an amount. They are NOT duplicates.
	Differing []Pair
}

// Compare finds the documents that say the same thing. Candidates come from a
// sketch of each document; every one is then verified on the whole shingle sets.
func Compare(docs []Fingerprint, t Thresholds) Matches {
	sets := make([][]uint64, len(docs))
	for i, d := range docs {
		sets[i] = d.shingles
	}
	var m Matches
	var same []Pair
	clash := map[[2]int]bool{}
	for _, c := range minhash.Candidates(sets, sketchSize, min(t.Resemblance, t.Containment)-candidateMargin) {
		p := Pair{A: c[0], B: c[1]}
		if len(sets[p.A]) > len(sets[p.B]) {
			p.A, p.B = p.B, p.A // the smaller is the one that can be contained
		}
		p.Resemblance = minhash.Resemblance(sets[p.A], sets[p.B])
		p.Containment = minhash.Containment(sets[p.A], sets[p.B])
		duplicate := p.Resemblance >= t.Resemblance
		if !duplicate && p.Containment < t.Containment {
			continue
		}
		switch {
		case replaced(docs[p.A].figures, docs[p.B].figures):
			m.Differing = append(m.Differing, p)
		case duplicate:
			same = append(same, p)
		default:
			m.Contained = append(m.Contained, p)
		}
	}
	// Two documents whose figures clash must not meet in one cluster through a
	// third that has none.
	for _, p := range m.Differing {
		clash[[2]int{min(p.A, p.B), max(p.A, p.B)}] = true
	}
	m.Duplicates = cluster(sets, docs, same)
	return m
}

// cluster joins the verified pairs, most alike first, refusing a join that
// would put two documents with clashing figures together.
func cluster(sets [][]uint64, docs []Fingerprint, pairs []Pair) []Cluster {
	slices.SortStableFunc(pairs, func(x, y Pair) int { return cmp.Compare(y.Resemblance, x.Resemblance) })
	of := map[int]int{} // document to cluster
	var groups [][]int
	members := func(doc int) (int, []int) {
		g, ok := of[doc]
		if !ok {
			g = len(groups)
			of[doc] = g
			groups = append(groups, []int{doc})
		}
		return g, groups[g]
	}
	for _, p := range pairs {
		ga, a := members(p.A)
		gb, b := members(p.B)
		if ga == gb || slices.ContainsFunc(a, func(x int) bool {
			return slices.ContainsFunc(b, func(y int) bool { return replaced(docs[x].figures, docs[y].figures) })
		}) {
			continue
		}
		for _, y := range b {
			of[y] = ga
		}
		groups[ga] = append(a, b...)
		groups[gb] = nil
	}
	var out []Cluster
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		slices.Sort(g)
		c := Cluster{Members: g, Score: 1}
		for i, a := range g {
			for _, b := range g[i+1:] {
				c.Score = min(c.Score, minhash.Resemblance(sets[a], sets[b]))
			}
		}
		out = append(out, c)
	}
	return out
}
