package document

import (
	"bytes"
	"compress/zlib"
	"slices"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// flatePDF is a PDF whose page content is text, compressed.
func flatePDF(t testing.TB, text string) []byte {
	t.Helper()
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := zw.Write([]byte("BT /F1 10 Tf (" + text + ") Tj ET")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	content := w.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: z.Bytes()})
	page := w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": content})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)}})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var thresholds = Thresholds{Resemblance: ResemblanceThreshold, Containment: ContainmentThreshold}

func prints(t *testing.T, texts ...[]string) []Fingerprint {
	t.Helper()
	var out []Fingerprint
	for _, lines := range texts {
		f, ok := Analyze(strings.Join(lines, "\n"))
		if !ok {
			t.Fatal("too short")
		}
		out = append(out, f)
	}
	return out
}

func TestCompareFindsCopiesAndExtracts(t *testing.T) {
	base := prose(1, 1200)
	m := Compare(prints(t, base, prose(2, 1200), edited(base, 100), base[:25], slices.Clone(base)), thresholds)
	if len(m.Duplicates) != 1 || !slices.Equal(m.Duplicates[0].Members, []int{0, 2, 4}) || m.Duplicates[0].Score < 0.9 || m.Duplicates[0].Score >= 1 {
		t.Errorf("duplicates %+v", m.Duplicates)
	}
	if len(m.Contained) != 3 || m.Contained[0].A != 3 || m.Contained[0].Containment != 1 || m.Contained[0].Resemblance > 0.3 {
		t.Errorf("contained %+v", m.Contained)
	}
	if len(m.Differing) != 0 {
		t.Errorf("differing %+v", m.Differing)
	}
}

// Two invoices from one template are not duplicates: a short one scores below
// the threshold, and one buried in long terms scores far above it and is held
// back because each has figures the other lacks.
func TestTwoInvoicesFromOneTemplateAreNotDuplicates(t *testing.T) {
	a := invoice("Ada Martin, 3 rue des Lilas", 118, 3, 450)
	b := invoice("Bruno Keller, 8 avenue Foch", 342, 17, 1290)
	p := prints(t, a, b)
	m := Compare(p, thresholds)
	if len(m.Duplicates)+len(m.Contained)+len(m.Differing) != 0 {
		t.Errorf("short invoices: %+v", m)
	}
	terms := prose(11, 800)
	p = prints(t, append(slices.Clone(a), terms...), append(slices.Clone(b), terms...), append(slices.Clone(a), terms...))
	m = Compare(p, thresholds)
	if len(m.Duplicates) != 1 || !slices.Equal(m.Duplicates[0].Members, []int{0, 2}) || len(m.Differing) != 2 {
		t.Fatalf("long invoices: %+v", m)
	}
	t.Logf("invoice template with 800 words of terms: resemblance %.3f", m.Differing[0].Resemblance)
	if m.Differing[0].Resemblance < ResemblanceThreshold {
		t.Errorf("the case does not exercise the figures: %.3f", m.Differing[0].Resemblance)
	}
}

// A document without figures resembles both of two that clash: it must not
// bring them into one group.
func TestAThirdDocumentDoesNotJoinTwoThatClash(t *testing.T) {
	body := prose(12, 600)
	m := Compare(prints(t, body, append(slices.Clone(body), "total 100"), append(slices.Clone(body), "total 200")), thresholds)
	if len(m.Duplicates) != 1 || len(m.Duplicates[0].Members) != 2 || len(m.Differing) != 1 {
		t.Errorf("%+v", m)
	}
}

func TestATextTooShortIsNotCompared(t *testing.T) {
	if _, ok := Analyze("only a few words"); ok {
		t.Error("compared")
	}
}
