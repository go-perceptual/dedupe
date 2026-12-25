package document

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-perceptual/dedupe/minhash"
	"golang.org/x/text/cases"
	"golang.org/x/text/currency"
	"golang.org/x/text/unicode/norm"
)

// The defaults, and why, are in the README; TestTheMeasurementsBehindTheDefaults
// prints the scores they were chosen from.
const (
	// ShingleWords is the number of consecutive words in a shingle.
	ShingleWords = 3
	// ResemblanceThreshold is the Jaccard index at or above which two documents
	// are reported as having similar text.
	ResemblanceThreshold = 0.8
	// ContainmentThreshold is the share of one document's shingles found in
	// another at or above which the first is reported as contained in it.
	ContainmentThreshold = 0.9
	// MinShingles is the fewest distinct shingles a text may have and still be
	// compared.
	MinShingles = 30
	// MaxPairs is how many pairs of each kind Compare lists; the rest are
	// counted.
	MaxPairs = 1000
	// sketchSize is the number of shingles sampled to find candidates, for a
	// standard error of at most 0.5/sqrt(128) = 0.045.
	sketchSize = 128
	// candidateMargin is how far below a threshold a sampled estimate may fall
	// and still be verified: more than four standard errors.
	candidateMargin = 0.2
)

// unspaced are the scripts written without spaces between words. Each of their
// characters is a token, so that shingles are character n-grams.
var unspaced = []*unicode.RangeTable{
	unicode.Han, unicode.Hiragana, unicode.Katakana,
	unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar,
}

// alone reports that c is a token by itself.
func alone(c rune) bool {
	// U+30FC, the prolonged sound mark, belongs to no one script.
	return c == 'ー' || unicode.In(c, unspaced...)
}

// superscripts are the raised digits and signs that NFKC writes as plain ones.
const superscripts = "⁰¹²³⁴⁵⁶⁷⁸⁹⁺⁻"

// raised marks with ^ a run of superscripts that follows a digit, so that 10²
// does not become 102. After a letter (m², H₂O) nothing is mistaken for it.
func raised(text string) string {
	var out strings.Builder
	var before rune
	for _, c := range text {
		if unicode.IsDigit(before) && strings.ContainsRune(superscripts, c) {
			out.WriteByte('^')
		}
		out.WriteRune(c)
		before = c
	}
	return out.String()
}

func dash(c rune) bool { return c == '-' || c == '−' || c == '–' }

// bracketed returns where the parenthesis closing r[open] is when what they
// hold is one figure, which in accounts means a negative one; -1 otherwise.
func bracketed(r []rune, open int) int {
	i := open + 1
	skip := func(in func(rune) bool) {
		for i < len(r) && (unicode.IsSpace(r[i]) || in(r[i])) {
			i++
		}
	}
	skip(func(c rune) bool { return dash(c) || unicode.Is(unicode.Sc, c) })
	if i == len(r) || !unicode.IsDigit(r[i]) {
		return -1
	}
	skip(func(c rune) bool { return unicode.IsDigit(c) || c == '.' || c == ',' })
	skip(func(c rune) bool { return c == '%' || c == '‰' || unicode.Is(unicode.Sc, c) })
	if i == len(r) || r[i] != ')' {
		return -1
	}
	return i
}

// marked reports that c is a box or a mark that answers a question.
func marked(c rune) bool { return c >= '☐' && c <= '☒' || c >= '✓' && c <= '✘' }

// signedAmounts parts a currency code written in capitals from the minus sign
// after it: EUR-4500 is a negative amount, not a compound word as COVID-19 is.
// It is done before the case is folded, which would make a code of "top-10".
func signedAmounts(text string) string {
	var b strings.Builder
	last := 0
	for i, c := range text {
		if i < 3 || !dash(c) || !currencyCode(text[i-3:i]) {
			continue
		}
		next, _ := utf8.DecodeRuneInString(text[i+utf8.RuneLen(c):])
		before, _ := utf8.DecodeLastRuneInString(text[:i-3])
		if unicode.IsDigit(next) && !unicode.IsLetter(before) {
			b.WriteString(text[last:i])
			b.WriteByte(' ')
			last = i
		}
	}
	b.WriteString(text[last:])
	return b.String()
}

// currencyCode reports an ISO 4217 code written in capitals.
func currencyCode(s string) bool {
	u, err := currency.ParseISO(s)
	return err == nil && u.String() == s
}

// Tokens splits a text into the words that are compared: compatibility
// normalised (NFKC), case folded, punctuation and spacing dropped. A decimal or
// grouping mark or a slash between two digits stays inside its number.
//
// What changes the meaning of a figure or an answer is kept, each as a token of
// its own: a minus sign before a number or a currency and one trailing a
// number, the parentheses around a figure alone, currency signs, mathematical
// signs, percent, a ^ where digits were raised after a digit, and check boxes
// and check marks. In Chinese, Japanese, Thai and the other scripts written
// without spaces, every character is a token.
func Tokens(text string) []string {
	text = strings.ReplaceAll(text, "\u00ad", "") // soft hyphen
	text = cases.Fold().String(norm.NFKC.String(raised(signedAmounts(text))))
	r := []rune(text)
	var out []string
	start, single := -1, false
	flush := func(end int) {
		if start >= 0 {
			out = append(out, string(r[start:end]))
			start = -1
		}
	}
	inNumber := func(i int) bool {
		return (r[i] == '.' || r[i] == ',' || r[i] == '/') && i > 0 && i+1 < len(r) && unicode.IsDigit(r[i-1]) && unicode.IsDigit(r[i+1])
	}
	trailing := func(i int) bool {
		return dash(r[i]) && i > 0 && (unicode.IsDigit(r[i-1]) || unicode.Is(unicode.Sc, r[i-1])) &&
			(i+1 == len(r) || !unicode.IsLetter(r[i+1]) && !unicode.IsDigit(r[i+1]))
	}
	minus := func(i int) bool {
		if !dash(r[i]) {
			return false
		}
		if i > 0 && (unicode.IsLetter(r[i-1]) || unicode.IsDigit(r[i-1])) {
			return false // a hyphen, or a range
		}
		return i+1 < len(r) && (unicode.IsDigit(r[i+1]) || unicode.Is(unicode.Sc, r[i+1]))
	}
	closing := -1
	for i, c := range r {
		switch {
		case unicode.IsMark(c):
			if start < 0 {
				start, single = i, false
			}
		case unicode.IsLetter(c) || unicode.IsDigit(c):
			if start >= 0 && (single || alone(c)) {
				flush(i)
			}
			if start < 0 {
				start, single = i, alone(c)
			}
		case inNumber(i):
		case minus(i) || trailing(i):
			flush(i)
			out = append(out, "-")
		case c == '(':
			flush(i)
			if closing = bracketed(r, i); closing >= 0 {
				out = append(out, "(")
			}
		case i == closing || unicode.In(c, unicode.Sc, unicode.Sm) || c == '%' || c == '‰' || c == '^' || marked(c):
			flush(i)
			out = append(out, string(c))
		default:
			flush(i)
		}
	}
	flush(len(r))
	return out
}

// Fingerprint is what is kept of one document to compare it.
type Fingerprint struct {
	// text is the tokens, separated by spaces: what says that two documents
	// have the same words, and which words differ.
	text     string
	shingles []uint64
}

// Analyze fingerprints a text. It returns false when the text is too short to
// be compared: below MinShingles distinct shingles.
func Analyze(text string) (Fingerprint, bool) {
	return analyze(Tokens(text), ShingleWords)
}

func analyze(tokens []string, k int) (Fingerprint, bool) {
	f := Fingerprint{text: strings.Join(tokens, " "), shingles: minhash.Shingles(tokens, k)}
	return f, len(f.shingles) >= MinShingles
}

// Thresholds says when two documents are reported. A zero field takes its
// default.
type Thresholds struct {
	Resemblance, Containment float64
	// MaxPairs bounds each list of pairs.
	MaxPairs int
}

func (t Thresholds) orDefaults() Thresholds {
	if t.Resemblance == 0 {
		t.Resemblance = ResemblanceThreshold
	}
	if t.Containment == 0 {
		t.Containment = ContainmentThreshold
	}
	if t.MaxPairs <= 0 {
		t.MaxPairs = MaxPairs
	}
	return t
}

// Pair is two documents, by index, and how alike their texts are.
type Pair struct {
	// A and B index the fingerprints. In Matches.Contained, A is the part and B
	// the whole.
	A, B int
	// Resemblance is the Jaccard index of the two shingle sets; Containment the
	// share of A found in B.
	Resemblance, Containment float64
	// Changes are the words that differ, at most maxChanges of them; More is
	// how many further places differ.
	Changes []Change
	More    int
}

// Matches is what Compare found.
//
// ⛔ None of it is a duplicate: only the text was compared, and two files with
// the same words may differ in what they show. Only identical bytes are.
type Matches struct {
	// SameText are the groups of documents whose words are the same, in order.
	SameText [][]int
	// Similar are pairs whose words are nearly the same. Each group of SameText
	// takes part through its first member only.
	Similar []Pair
	// Contained are the pairs where one document is an extract or an earlier
	// version of another without resembling it enough to be similar.
	Contained []Pair
	// SimilarOmitted and ContainedOmitted count the pairs left out of the two
	// lists, which keep the most alike.
	SimilarOmitted, ContainedOmitted int
}

// ranking keeps the best max pairs of a stream, in memory bounded by twice max.
type ranking struct {
	pairs        []Pair
	max, omitted int
	by           func(Pair) float64
}

func (r *ranking) add(p Pair) {
	r.pairs = append(r.pairs, p)
	if len(r.pairs) >= 2*r.max {
		r.trim()
	}
}

func (r *ranking) trim() {
	slices.SortFunc(r.pairs, func(x, y Pair) int {
		return cmp.Or(cmp.Compare(r.by(y), r.by(x)), cmp.Compare(y.Resemblance, x.Resemblance),
			cmp.Compare(x.A, y.A), cmp.Compare(x.B, y.B))
	})
	if len(r.pairs) > r.max {
		r.omitted += len(r.pairs) - r.max
		r.pairs = r.pairs[:r.max]
	}
}

// Compare finds the documents that say the same thing. Candidates come from a
// sketch of each document; every one is then verified on the whole shingle sets.
// It returns ctx's error when ctx ends first.
func Compare(ctx context.Context, docs []Fingerprint, t Thresholds) (Matches, error) {
	t = t.orDefaults()
	var m Matches

	// Documents with the same words are one for the rest: a thousand copies are
	// one group, not half a million pairs.
	first := map[string]int{} // text to position in reps
	var reps []int
	var groups [][]int
	var sets [][]uint64
	for i, d := range docs {
		g, ok := first[d.text]
		if !ok {
			g = len(reps)
			first[d.text] = g
			reps = append(reps, i)
			groups = append(groups, nil)
			sets = append(sets, d.shingles)
		}
		groups[g] = append(groups[g], i)
	}
	for _, g := range groups {
		if len(g) > 1 {
			m.SameText = append(m.SameText, g)
		}
	}

	similar := &ranking{max: t.MaxPairs, by: func(p Pair) float64 { return p.Resemblance }}
	contained := &ranking{max: t.MaxPairs, by: func(p Pair) float64 { return p.Containment }}
	share := min(t.Resemblance, t.Containment) - candidateMargin
	n := 0
	minhash.EachCandidate(ctx, sets, sketchSize, share, func(a, b int) bool {
		if n++; n%256 == 0 && ctx.Err() != nil {
			return false
		}
		if len(sets[a]) > len(sets[b]) {
			a, b = b, a // the smaller is the one that can be contained
		}
		p := Pair{A: reps[a], B: reps[b]}
		p.Resemblance = minhash.Resemblance(sets[a], sets[b])
		p.Containment = minhash.Containment(sets[a], sets[b])
		switch {
		case p.Resemblance >= t.Resemblance:
			p.A, p.B = min(p.A, p.B), max(p.A, p.B) // neither is inside the other: input order
			similar.add(p)
		case p.Containment >= t.Containment:
			contained.add(p)
		}
		return true
	})
	similar.trim()
	contained.trim()
	m.Similar, m.SimilarOmitted = similar.pairs, similar.omitted
	m.Contained, m.ContainedOmitted = contained.pairs, contained.omitted

	// The words that differ are worked out only for the pairs that are listed.
	for _, list := range [][]Pair{m.Similar, m.Contained} {
		for i := range list {
			if ctx.Err() != nil {
				return Matches{}, ctx.Err()
			}
			p := &list[i]
			p.Changes, p.More = changes(strings.Fields(docs[p.A].text), strings.Fields(docs[p.B].text))
		}
	}
	if err := ctx.Err(); err != nil {
		return Matches{}, err
	}
	return m, nil
}
