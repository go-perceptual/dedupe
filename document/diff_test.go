package document

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// The script of myers, applied to a, gives b, and is as short as the longest
// common subsequence allows.
func TestMyersAgainstDynamicProgramming(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	seq := func() []string {
		s := make([]string, r.IntN(30))
		for i := range s {
			s[i] = string(rune('a' + r.IntN(4)))
		}
		return s
	}
	lcs := func(a, b []string) int {
		row := make([]int, len(b)+1)
		for i := range a {
			prev := 0
			for j := range b {
				keep := row[j+1]
				if a[i] == b[j] {
					row[j+1] = prev + 1
				} else {
					row[j+1] = max(row[j+1], row[j])
				}
				prev = keep
			}
		}
		return row[len(b)]
	}
	for range 3000 {
		a, b := seq(), seq()
		var got []string
		at, edits := 0, 0
		for _, s := range myers(a, b) {
			got = append(got, a[at:s.x0]...)
			got = append(got, b[s.y0:s.y1]...)
			at = s.x1
			edits += s.x1 - s.x0 + s.y1 - s.y0
		}
		got = append(got, a[at:]...)
		if !slices.Equal(got, b) {
			t.Fatalf("%v to %v gives %v", a, b, got)
		}
		if want := len(a) + len(b) - 2*lcs(a, b); len(a) > 0 && len(b) > 0 && edits != want {
			t.Fatalf("%v to %v: %d edits, want %d", a, b, edits, want)
		}
	}
}

func TestADifferenceShownIsBounded(t *testing.T) {
	a, b := []string{"x", "end"}, []string{"y", "end"}
	for range maxEdits {
		a, b = append([]string{"a"}, a...), append([]string{"b"}, b...)
	}
	// Past the bound on the work, the whole stretch is one change, cut short.
	got, more := changes(a, b)
	if len(got) != 1 || more != 0 || !strings.HasSuffix(got[0].A, " …") || len(strings.Fields(got[0].A)) != maxChangeWords+1 {
		t.Errorf("%+v, %d more", got, more)
	}
	long := strings.Repeat("z", 100)
	got, _ = changes([]string{long}, nil)
	if len(got) != 1 || got[0].A != strings.Repeat("z", maxWordRunes)+"…" || got[0].B != "" {
		t.Errorf("%+v", got)
	}
	if got, more = changes(a, a); got != nil || more != 0 {
		t.Errorf("equal texts: %+v, %d", got, more)
	}
	// Two differences close together are shown as one, two far apart as two.
	got, _ = changes(strings.Fields("a b c d e f g h i j"), strings.Fields("a B c D e f g h I j"))
	want := []Change{{A: "a b c d e", B: "a B c D e"}, {A: "h i j", B: "h I j"}}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got := shown(Tokens("中文ab中文"), 0, 9); got != "中文 ab 中文" {
		t.Errorf("%q", got)
	}
}

func TestSignsAndSymbolsAreTokens(t *testing.T) {
	for text, want := range map[string]string{
		"-4500":         "- 4500",
		"(−12,50 €)":    "( - 12,50 € )",
		"–$3":           "- $ 3",
		"10-20":         "10 20",
		"A-4":           "a 4",
		"- item":        "item",
		"a - b":         "a b",
		"5% +3 x<=2":    "5 % + 3 x < = 2",
		"£1.000,00‰ ¥7": "£ 1.000,00 ‰ ¥ 7",
		"東京タワー":         "東 京 タ ワ ー",
		"hello世界42":     "hello 世 界 42",
	} {
		if got := strings.Join(Tokens(text), " "); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
