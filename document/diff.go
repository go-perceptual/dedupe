package document

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// The bounds of what is shown of a difference.
const (
	maxChanges     = 8
	maxChangeWords = 12
	maxWordRunes   = 40
	// maxEdits bounds the work and memory of one comparison (quadratic in it).
	// Beyond it the whole differing stretch is shown as one change.
	maxEdits = 1000
)

// Change is one place where two texts differ: the words of each, with one word
// of context either side. A side is cut short with an ellipsis.
type Change struct {
	A, B string
}

// span is the stretch a[x0:x1] replaced by b[y0:y1].
type span struct{ x0, x1, y0, y1 int }

// changes returns the places where a and b differ, and how many were left out.
func changes(a, b []string) ([]Change, int) {
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		lo++
	}
	hi := 0
	for hi < len(a)-lo && hi < len(b)-lo && a[len(a)-1-hi] == b[len(b)-1-hi] {
		hi++
	}
	if lo == len(a) && lo == len(b) {
		return nil, 0
	}
	spans := myers(a[lo:len(a)-hi], b[lo:len(b)-hi])
	// Differences separated by two words or less are shown as one.
	var joined []span
	for _, s := range spans {
		if n := len(joined); n > 0 && s.x0-joined[n-1].x1 <= 2 {
			joined[n-1].x1, joined[n-1].y1 = s.x1, s.y1
			continue
		}
		joined = append(joined, s)
	}
	var out []Change
	for i, s := range joined {
		if i == maxChanges {
			return out, len(joined) - i
		}
		out = append(out, Change{
			A: shown(a, lo+s.x0-1, lo+s.x1+1),
			B: shown(b, lo+s.y0-1, lo+s.y1+1),
		})
	}
	return out, 0
}

// shown writes t[from:to] for a person.
func shown(t []string, from, to int) string {
	from, to = max(from, 0), min(to, len(t))
	cut := to-from > maxChangeWords
	if cut {
		to = from + maxChangeWords
	}
	var b strings.Builder
	prev := false
	for _, w := range t[from:to] {
		first, _ := utf8.DecodeRuneInString(w)
		single := alone(first)
		if b.Len() > 0 && !(prev && single) {
			b.WriteByte(' ')
		}
		prev = single
		if r := []rune(w); len(r) > maxWordRunes {
			w = string(r[:maxWordRunes]) + "…"
		}
		b.WriteString(w)
	}
	if cut {
		b.WriteString(" …")
	}
	return b.String()
}

// myers is the shortest edit script of E. Myers, "An O(ND) Difference Algorithm
// and Its Variations", Algorithmica 1986, as maximal stretches in order.
func myers(a, b []string) []span {
	n, m := len(a), len(b)
	whole := []span{{0, n, 0, m}}
	if n == 0 || m == 0 {
		return whole
	}
	limit := min(n+m, maxEdits)
	off := limit + 1
	v := make([]int, 2*off+1)
	var trace [][]int // trace[d][k+d] is the furthest x on diagonal k after d edits
	found := -1
	for d := 0; d <= limit && found < 0; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[off+k] = x
			if x >= n && y >= m {
				found = d
				break
			}
		}
		trace = append(trace, slices.Clone(v[off-d:off+d+1]))
	}
	if found < 0 {
		return whole
	}
	var back []span // one edit each, last first
	for d, x, y := found, n, m; d > 0; d-- {
		prev, k := trace[d-1], x-y
		at := func(k int) int { return prev[k+d-1] }
		var px, py int
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			px = at(k + 1)
			py = px - (k + 1)
			back = append(back, span{px, px, py, py + 1})
		} else {
			px = at(k - 1)
			py = px - (k - 1)
			back = append(back, span{px, px + 1, py, py})
		}
		x, y = px, py
	}
	var out []span
	for i := len(back) - 1; i >= 0; i-- {
		s := back[i]
		if l := len(out) - 1; l >= 0 && s.x0 == out[l].x1 && s.y0 == out[l].y1 {
			out[l].x1, out[l].y1 = s.x1, s.y1
			continue
		}
		out = append(out, s)
	}
	return out
}
