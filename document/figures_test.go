package document

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Writings that a reader takes for different figures or answers.
func TestFiguresThatDifferAreNotTheSameWords(t *testing.T) {
	for _, c := range [][2]string{
		{"Result (4,500) EUR", "Result 4,500 EUR"},
		{"Result (€ 4.500,00)", "Result € 4.500,00"},
		{"Change (12 %)", "Change 12 %"},
		{"Balance 4500-", "Balance 4500"},
		{"Balance 4500 €- due", "Balance 4500 € due"},
		{"an area of 10² m", "an area of 102 m"},
		{"a dose of 10⁻³ g", "a dose of 10-3 g"},
		{"a share of 5/6", "a share of 5 6"},
		{"yes ☒ no ☐", "yes ☐ no ☒"},
		{"done ✓ sent ✗", "done ✗ sent ✓"},
	} {
		if a, b := Tokens(c[0]), Tokens(c[1]); slices.Equal(a, b) {
			t.Errorf("%q and %q are both %q", c[0], c[1], a)
		}
	}
}

func TestHowFiguresAreSplit(t *testing.T) {
	for text, want := range map[string]string{
		"(4,500)":                "( 4,500 )",
		"( -$ 4 500,00 % )":      "( - $ 4 500,00 % )",
		"(see page 4)":           "see page 4",
		"(4 to 5)":               "4 to 5",
		"(4":                     "4",
		"()":                     "",
		"note 4)":                "note 4",
		"4500- due":              "4500 - due",
		"4500-":                  "4500 -",
		"4500-.":                 "4500 -",
		"4-5":                    "4 5",
		"pre- and post":          "pre and post",
		"10² + x² + H₂O":         "10 ^ 2 + x2 + h2o",
		"5/6 and/or 12/11/2026":  "5/6 and or 12/11/2026",
		"-":                      "",
		"• a list ◦ of bullets ": "a list of bullets",
	} {
		if got := strings.Join(Tokens(text), " "); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// Documents with nothing in common give no candidate, so the look for them has
// to ask its context itself.
func TestCompareStopsWhereNoPairIsACandidate(t *testing.T) {
	docs := prints(t, prose(1, 100), prose(2, 100), prose(3, 100))
	left := 1
	_, err := Compare(expiring{context.Background(), &left}, docs, Thresholds{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	// Asked for the first document, for the second, where the look stopped,
	// and once by Compare.
	if asked := 1 - left; asked != 3 {
		t.Errorf("asked %d times, want 3", asked)
	}
}
