package minhash

import (
	"context"
	"math"
	"slices"
	"strconv"
	"testing"
)

func numbers(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, strconv.Itoa(i))
	}
	return out
}

func TestShingles(t *testing.T) {
	a := Shingles([]string{"a", "b", "c", "a", "b"}, 2)
	if len(a) != 3 || !slices.IsSorted(a) {
		t.Errorf("%v", a)
	}
	if Shingles([]string{"a"}, 2) != nil || Shingles([]string{"a"}, 0) != nil {
		t.Error("a shingle from too little")
	}
	// The boundary between words is part of the shingle.
	if slices.Equal(Shingles([]string{"ab", "c"}, 2), Shingles([]string{"a", "bc"}, 2)) {
		t.Error("ab c and a bc are one shingle")
	}
}

func TestMeasures(t *testing.T) {
	a, b := Shingles(numbers(0, 100), 1), Shingles(numbers(50, 150), 1)
	if Intersection(a, b) != 50 || Resemblance(a, b) != 1.0/3 || Containment(a, b) != 0.5 {
		t.Error(Intersection(a, b), Resemblance(a, b), Containment(a, b))
	}
	if Resemblance(nil, nil) != 0 || Containment(nil, a) != 0 {
		t.Error("empty sets")
	}
	if len(Sketch(a, 10)) != 10 || len(Sketch(a, 1000)) != 100 || len(Sketch(a, -1)) != 0 {
		t.Error("sketch sizes")
	}
}

// The sample is uniform: its estimate of containment is within the stated
// error, here four standard errors over many sets.
func TestTheSampleEstimatesContainment(t *testing.T) {
	const n = 128
	a := Shingles(numbers(0, 2000), 1)
	for shift := 0; shift <= 2000; shift += 100 {
		b := Shingles(numbers(shift, shift+2000), 1)
		est := Containment(Sketch(a, n), b)
		if d := math.Abs(est - Containment(a, b)); d > 4*0.5/math.Sqrt(n) {
			t.Errorf("shift %d: estimate %v, exact %v", shift, est, Containment(a, b))
		}
	}
}

func TestCandidates(t *testing.T) {
	sets := [][]uint64{
		Shingles(numbers(0, 1000), 1),
		Shingles(numbers(0, 100), 1),     // inside 0
		Shingles(numbers(5000, 6000), 1), // alone
		Shingles(numbers(10, 1010), 1),   // like 0
		nil,
	}
	got := Candidates(sets, 128, 0.7)
	want := [][2]int{{0, 1}, {0, 3}, {1, 3}}
	if !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}

	var each [][2]int
	EachCandidate(context.Background(), sets, 128, 0.7, func(a, b int) bool {
		each = append(each, [2]int{a, b})
		return true
	})
	slices.SortFunc(each, func(a, b [2]int) int { return slices.Compare(a[:], b[:]) })
	if !slices.Equal(each, want) {
		t.Errorf("each: %v", each)
	}
	calls := 0
	EachCandidate(context.Background(), sets, 128, 0.7, func(int, int) bool { calls++; return false })
	if calls != 1 {
		t.Errorf("%d calls after a refusal", calls)
	}

	// The context is asked for every set, when it is indexed and when it is
	// looked up, and nothing more is done once it has ended.
	for left, found := range map[int]int{0: 0, len(sets): 0, 2 * len(sets): len(want)} {
		calls, asked := 0, left
		EachCandidate(ending{context.Background(), &asked}, sets, 128, 0.7, func(int, int) bool { calls++; return true })
		if calls != found {
			t.Errorf("after %d answers: %d pairs, want %d", left, calls, found)
		}
	}
}

// ending is a context that has ended once it was asked left times.
type ending struct {
	context.Context
	left *int
}

func (e ending) Err() error {
	if *e.left--; *e.left < 0 {
		return context.Canceled
	}
	return nil
}
