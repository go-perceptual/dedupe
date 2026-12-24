package document

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/go-perceptual/dedupe/minhash"
)

func textOf(t *testing.T, name string, data []byte) string {
	t.Helper()
	text, _, err := Read(context.Background(), write(t, name, data), Limits{})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return text
}

// edited replaces one word in every step words.
func edited(lines []string, step int) []string {
	n := 0
	out := slices.Clone(lines)
	for i, l := range out {
		w := strings.Fields(l)
		for j := range w {
			if n++; n%step == 0 {
				w[j] = "changed"
			}
		}
		out[i] = strings.Join(w, " ")
	}
	return out
}

// The pairs the defaults were chosen from, scored for k = 1 to 5. Run with
// -v to read the table.
func TestTheMeasurementsBehindTheDefaults(t *testing.T) {
	base := prose(1, 1200)
	same := textOf(t, "a.docx", docx(t, base))
	legal := prose(9, 500) // boilerplate shared by two otherwise unrelated letters
	cases := []struct {
		name string
		a, b string
	}{
		{"docx vs pdf export", same, textOf(t, "a.pdf", pdf(t, append(slices.Clone(base), "footnoteword"), 90, ""))},
		{"1 word in 100 edited", same, strings.Join(edited(base, 100), "\n")},
		{"1 word in 30 edited", same, strings.Join(edited(base, 30), "\n")},
		{"1 word in 10 edited", same, strings.Join(edited(base, 10), "\n")},
		{"unrelated", same, strings.Join(prose(2, 1200), "\n")},
		{"invoices, one template", strings.Join(invoice("Ada Martin, 3 rue des Lilas", 118, 3, 450), "\n"), strings.Join(invoice("Bruno Keller, 8 avenue Foch", 342, 17, 1290), "\n")},
		{"500 shared words of 700", strings.Join(append(slices.Clone(legal), prose(3, 200)...), "\n"), strings.Join(append(slices.Clone(legal), prose(4, 200)...), "\n")},
		{"extract (first quarter)", strings.Join(base[:len(base)/4], "\n"), same},
	}
	t.Logf("%-26s %s", "pair", "resemblance/containment for k=1..5; figures replaced")
	for _, c := range cases {
		row := ""
		var fig bool
		for k := 1; k <= 5; k++ {
			a, _ := analyze(Tokens(c.a), k)
			b, _ := analyze(Tokens(c.b), k)
			row += "  " + format2(minhash.Resemblance(a.shingles, b.shingles)) + "/" + format2(minhash.Containment(a.shingles, b.shingles))
			fig = replaced(a.figures, b.figures)
		}
		t.Logf("%-26s%s  %v", c.name, row, fig)
	}
}

func format2(f float64) string {
	i := int(f*100 + 0.5)
	return string([]byte{byte('0' + i/100), '.', byte('0' + i/10%10), byte('0' + i%10)})
}
