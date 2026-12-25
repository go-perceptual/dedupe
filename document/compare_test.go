package document

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"reflect"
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

func compare(t *testing.T, docs []Fingerprint, th Thresholds) Matches {
	t.Helper()
	m, err := Compare(context.Background(), docs, th)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCompareFindsCopiesAndExtracts(t *testing.T) {
	base := prose(1, 1200)
	m := compare(t, prints(t, base, prose(2, 1200), edited(base, 100), base[:25], slices.Clone(base)), Thresholds{})
	if len(m.SameText) != 1 || !slices.Equal(m.SameText[0], []int{0, 4}) {
		t.Errorf("same text %v", m.SameText)
	}
	if len(m.Similar) != 1 || m.Similar[0].A+m.Similar[0].B != 2 || m.Similar[0].Resemblance >= 1 || len(m.Similar[0].Changes) != maxChanges || m.Similar[0].More == 0 {
		t.Errorf("similar %+v", m.Similar)
	}
	if len(m.Contained) != 2 || m.Contained[0].A != 3 || m.Contained[0].Containment != 1 || m.Contained[0].Resemblance > 0.3 {
		t.Errorf("contained %+v", m.Contained)
	}
	if m.SimilarOmitted+m.ContainedOmitted != 0 {
		t.Errorf("omitted %d %d", m.SimilarOmitted, m.ContainedOmitted)
	}
}

// Long documents that differ in a way that changes what they say score close to
// 1. None of them may be reported as the same text, and the words that differ
// are shown.
func TestADifferenceThatMattersIsNeverTheSameText(t *testing.T) {
	body := prose(11, 1800)
	doc := func(clause string) []string {
		return append(append(slices.Clone(body[:75]), clause), body[75:]...)
	}
	for _, c := range []struct {
		name, a, b   string
		wantA, wantB string
	}{
		{"negation", "The supplier shall deliver the goods.", "The supplier shall not deliver the goods.", "shall deliver", "shall not deliver"},
		{"party and city", "This agreement binds Ada Martin of Nantes.", "This agreement binds Bruno Keller of Lyon.", "ada martin of nantes", "bruno keller of lyon"},
		{"clause deleted", "Either party may terminate with thirty days notice in writing.", "", "terminate", ""},
		{"amounts swapped", "The deposit is 100 and the fee is 900 in total.", "The deposit is 900 and the fee is 100 in total.", "100", "900"},
		{"sign", "The balance carried forward is -4500 on that day.", "The balance carried forward is 4500 on that day.", "- 4500", "4500"},
		{"sign after currency", "The balance is −€4500 on that day.", "The balance is €4500 on that day.", "- €", "€"},
		{"currency", "The price of the licence is $ 250 each year.", "The price of the licence is € 250 each year.", "$", "€"},
		{"percent", "The discount applied to the order is 20 % overall.", "The discount applied to the order is 20 ‰ overall.", "%", "‰"},
		{"comparison", "The temperature must be < 40 degrees at all times.", "The temperature must be > 40 degrees at all times.", "<", ">"},
	} {
		m := compare(t, prints(t, doc(c.a), doc(c.b)), Thresholds{})
		if len(m.SameText) != 0 || len(m.Similar) != 1 {
			t.Errorf("%s: same %v, similar %d", c.name, m.SameText, len(m.Similar))
			continue
		}
		var a, b []string
		for _, ch := range m.Similar[0].Changes {
			a, b = append(a, ch.A), append(b, ch.B)
		}
		if got := strings.Join(a, " | "); !strings.Contains(got, c.wantA) {
			t.Errorf("%s: A differs in %q, want %q", c.name, got, c.wantA)
		}
		if got := strings.Join(b, " | "); !strings.Contains(got, c.wantB) {
			t.Errorf("%s: B differs in %q, want %q", c.name, got, c.wantB)
		}
	}
}

// Text written without spaces is compared by its characters.
func TestNearDuplicatesWrittenWithoutSpacesAreFound(t *testing.T) {
	for name, c := range map[string][3]string{
		"chinese":  {"本合同由甲方和乙方于今日签订，双方同意按照以下条款履行各自的义务，任何一方不得擅自变更或者解除本合同的约定内容。", "甲方应当", "乙方应当"},
		"japanese": {"この契約は甲と乙の間で締結され、両当事者は以下の条項に従ってそれぞれの義務を履行することに同意するものとします。", "サーバー", "サービス"},
		"thai":     {"สัญญานี้ทำขึ้นระหว่างผู้ว่าจ้างและผู้รับจ้างโดยทั้งสองฝ่ายตกลงกันดังต่อไปนี้ทุกประการ", "ซื้อ", "ขาย"},
	} {
		m := compare(t, prints(t, []string{c[0] + c[1] + c[0]}, []string{c[0] + c[2] + c[0]}), Thresholds{})
		if len(m.SameText) != 0 || len(m.Similar) != 1 || len(m.Similar[0].Changes) != 1 {
			t.Errorf("%s: %+v", name, m)
			continue
		}
		if ch := m.Similar[0].Changes[0]; ch.A == ch.B {
			t.Errorf("%s: %+v", name, ch)
		}
	}
}

func TestThePairsListedAreBounded(t *testing.T) {
	terms := prose(11, 800)
	var texts [][]string
	for i := range 60 {
		texts = append(texts, append(invoice("customer", 100+i, 1+i%28, 450+i), terms...))
	}
	docs := prints(t, texts...)
	all := compare(t, docs, Thresholds{MaxPairs: 5000})
	if len(all.Similar) != 60*59/2 || all.SimilarOmitted != 0 {
		t.Fatalf("%d pairs, %d omitted", len(all.Similar), all.SimilarOmitted)
	}
	few := compare(t, docs, Thresholds{MaxPairs: 7})
	if len(few.Similar) != 7 || few.SimilarOmitted != 60*59/2-7 {
		t.Fatalf("%d pairs, %d omitted", len(few.Similar), few.SimilarOmitted)
	}
	// The ones kept are the most alike.
	for i, p := range few.Similar {
		if p.Resemblance != all.Similar[i].Resemblance || p.A != all.Similar[i].A || p.B != all.Similar[i].B {
			t.Errorf("pair %d: %v, want %v", i, p, all.Similar[i])
		}
	}
	if d := compare(t, docs, Thresholds{}); len(d.Similar) != MaxPairs || d.SimilarOmitted != 60*59/2-MaxPairs {
		t.Errorf("default: %d pairs, %d omitted", len(d.Similar), d.SimilarOmitted)
	}
	// A thousand copies are one group, not half a million pairs.
	same := make([]Fingerprint, 1000)
	for i := range same {
		same[i] = docs[0]
	}
	if m := compare(t, same, Thresholds{}); len(m.SameText) != 1 || len(m.SameText[0]) != 1000 || len(m.Similar) != 0 {
		t.Errorf("copies: %d groups, %d pairs", len(m.SameText), len(m.Similar))
	}
}

// expiring is over after it has been asked a number of times.
type expiring struct {
	context.Context
	left *int
}

func (e expiring) Err() error {
	if *e.left--; *e.left < 0 {
		return context.Canceled
	}
	return nil
}

func TestCompareStopsWithItsContext(t *testing.T) {
	terms := prose(11, 100)
	var texts [][]string
	for i := range 40 {
		texts = append(texts, append(invoice("customer", 100+i, 1, 450), terms...))
	}
	docs := prints(t, texts...)
	for _, asked := range []int{0, 1, 2, 5} {
		left := asked
		m, err := Compare(expiring{context.Background(), &left}, docs, Thresholds{})
		// No matches at all with the error: find relies on it.
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(m, Matches{}) {
			t.Errorf("after %d: %+v, %v", asked, m, err)
		}
	}
}

func TestATextTooShortIsNotCompared(t *testing.T) {
	if _, ok := Analyze("only a few words"); ok {
		t.Error("compared")
	}
}
