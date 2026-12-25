// Package minhash compares sets of word shingles: exact resemblance and
// containment, and a bottom-k MinHash sketch to find the pairs worth comparing
// without comparing every pair.
//
// Shingle hashes are mixed so that their order is effectively random, and a set
// is kept sorted. Its first n elements are therefore a uniform sample of it:
// the single-hash-function variant of MinHash (Broder, "On the resemblance and
// containment of documents", SEQUENCES 1997, doi 10.1109/SEQUEN.1997.666900).
// The fraction of A's sample found in B estimates |A∩B|/|A|, the containment of
// A in B, with a standard error of at most 0.5/sqrt(n).
//
// Containment is what the sample is searched for, not resemblance, because
// containment is never below resemblance: a pair that resembles at t has at
// least t of each side in the other. One index therefore finds both, and also
// finds an extract of a long document, which banding (LSH) misses.
//
// Nothing here knows about files or documents.
package minhash

import (
	"context"
	"slices"
)

// Shingles returns the set of hashes of every run of k consecutive tokens,
// sorted and without duplicates. Fewer than k tokens, or k < 1, give an empty
// set.
func Shingles(tokens []string, k int) []uint64 {
	if k < 1 || len(tokens) < k {
		return nil
	}
	out := make([]uint64, 0, len(tokens)-k+1)
	for i := 0; i+k <= len(tokens); i++ {
		h := uint64(14695981039346656037) // FNV-1a
		for _, t := range tokens[i : i+k] {
			for j := 0; j < len(t); j++ {
				h = (h ^ uint64(t[j])) * 1099511628211
			}
			h = (h ^ 0xff) * 1099511628211 // no byte of valid UTF-8 is 0xff
		}
		out = append(out, mix(h))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// mix is the finaliser of splitmix64: FNV alone orders similar strings alike.
func mix(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

// Sketch is the n smallest elements of a set returned by Shingles.
func Sketch(set []uint64, n int) []uint64 {
	return set[:min(max(n, 0), len(set))]
}

// Intersection is the number of elements two sorted sets share.
func Intersection(a, b []uint64) int {
	n := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			n, i, j = n+1, i+1, j+1
		}
	}
	return n
}

// Resemblance is the Jaccard index |a∩b|/|a∪b|, 0 when both are empty.
func Resemblance(a, b []uint64) float64 {
	i := Intersection(a, b)
	if u := len(a) + len(b) - i; u > 0 {
		return float64(i) / float64(u)
	}
	return 0
}

// Containment is |a∩b|/|a|, the share of a found in b, 0 when a is empty.
func Containment(a, b []uint64) float64 {
	if len(a) == 0 {
		return 0
	}
	return float64(Intersection(a, b)) / float64(len(a))
}

// Candidates returns the pairs of sets, each as two indices in increasing
// order, of which one appears to hold at least share of the other, judged on a
// sketch of n elements. The pairs are candidates: verify each with Resemblance
// or Containment. Because the judgement is an estimate, pass a share a few
// standard errors below the one that matters.
//
// The pairs are sorted. The work is linear in the total size of the sets plus
// the number of sketch elements they share.
func Candidates(sets [][]uint64, n int, share float64) [][2]int {
	out := [][2]int{}
	EachCandidate(context.Background(), sets, n, share, func(a, b int) bool {
		out = append(out, [2]int{a, b})
		return true
	})
	slices.SortFunc(out, func(x, y [2]int) int { return slices.Compare(x[:], y[:]) })
	return out
}

// EachCandidate calls yield once for every pair Candidates would return, a < b,
// in no set order, until yield returns false or ctx ends: ctx.Err() says
// afterwards whether every pair was seen. It holds no list of pairs, whose
// number is quadratic when the sets resemble each other.
func EachCandidate(ctx context.Context, sets [][]uint64, n int, share float64, yield func(a, b int) bool) {
	index := map[uint64][]int{}
	for i, s := range sets {
		if ctx.Err() != nil {
			return
		}
		for _, h := range Sketch(s, n) {
			index[h] = append(index[h], i)
		}
	}
	// holds reports that enough of the sample of a is in b.
	holds := func(a, hits int) bool { return float64(hits) >= share*float64(len(Sketch(sets[a], n))) }
	hits := map[int]int{}
	for b, s := range sets {
		if ctx.Err() != nil {
			return
		}
		clear(hits)
		for _, h := range s {
			for _, a := range index[h] {
				if a != b {
					hits[a]++
				}
			}
		}
		for a, c := range hits {
			if !holds(a, c) {
				continue
			}
			// A pair is found from either side. When both find it, the turn of
			// the lower index reports it.
			if a < b {
				if other := Intersection(Sketch(sets[b], n), sets[a]); other > 0 && holds(b, other) {
					continue
				}
			}
			if !yield(min(a, b), max(a, b)) {
				return
			}
		}
	}
}
