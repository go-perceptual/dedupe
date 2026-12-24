package document

// What each early return is there for, where its absence shows only in the
// work done or in an answer that should not have been given.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func canceled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// The search of a PDF goes on without looking at the errors of the reader,
// because what comes with one of them is empty.
func TestWhatTheReaderCannotResolveIsEmpty(t *testing.T) {
	broken := func(reader.Ref) (reader.Object, error) { return nil, errors.New("broken") }
	if o, err := reader.Resolve(reader.Ref{Num: 1}, broken); err == nil || o != nil {
		t.Errorf("a failed reference gave %v, %v", o, err)
	}
	if d, ok := reader.ToDict(nil); ok || d != nil {
		t.Errorf("nothing gave the dictionary %v", d)
	}
	if cat, err := new(reader.Document).Catalog(); err == nil || cat != nil {
		t.Errorf("no catalogue gave %v, %v", cat, err)
	}
}

func TestCompareWithNothingToListStillReportsItsContext(t *testing.T) {
	docs := prints(t, prose(1, 100), prose(2, 100))
	if _, err := Compare(canceled(), docs, Thresholds{}); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestCompareAsksItsContextAmongTheCandidates(t *testing.T) {
	terms := prose(11, 800)
	var texts [][]string
	for i := range 40 {
		texts = append(texts, append(invoice("customer", 100+i, 1, 450), terms...))
	}
	docs := prints(t, texts...)
	const candidates = 40 * 39 / 2
	left := 1 << 30
	m, err := Compare(expiring{context.Background(), &left}, docs, Thresholds{MaxPairs: 5})
	if err != nil {
		t.Fatal(err)
	}
	// Twice per document in the look for candidates, every 256th candidate,
	// once per pair listed, and once at the end.
	want := 2*len(docs) + candidates/256 + len(m.Similar) + len(m.Contained) + 1
	if asked := 1<<30 - left; asked != want {
		t.Errorf("asked %d times, want %d", asked, want)
	}
}

func TestNothingToDiffCostsOneAllocation(t *testing.T) {
	b := strings.Fields("one two three four five")
	if n := testing.AllocsPerRun(100, func() { myers(nil, b) }); n > 1 {
		t.Errorf("%v allocations", n)
	}
}

func TestAnOpenDocumentWithTooMuchTextIsRefused(t *testing.T) {
	data := odf(t, "text", prose(3, 400))
	refusal(t, "odt", "more text than the limit", data, Limits{MaxText: 64})
}

func TestAPDFWithMoreThanIsSearchedMayHoldImages(t *testing.T) {
	form := func(w *reader.Writer, inner reader.Dict) reader.Object {
		return w.Add(&reader.Stream{Dict: reader.Dict{"Subtype": reader.Name("Form"),
			"Resources": reader.Dict{"XObject": inner}}, Raw: []byte(" ")})
	}
	for name, fill := range map[string]func(w *reader.Writer, page, catalog reader.Dict){
		"too many": func(w *reader.Writer, page, _ reader.Dict) {
			f := form(w, reader.Dict{})
			all := reader.Dict{}
			for i := range maxXObjects + 1 {
				all[reader.Name(fmt.Sprint("X", i))] = f
			}
			page["Resources"].(reader.Dict)["XObject"] = all
		},
		"too deep": func(w *reader.Writer, page, _ reader.Dict) {
			f := form(w, reader.Dict{})
			for range maxFormDepth + 1 {
				f = form(w, reader.Dict{"F": f})
			}
			page["Resources"].(reader.Dict)["XObject"] = reader.Dict{"F": f}
		},
	} {
		if got := readDoc(t, richPDF(t, fill)).Unread; !slices.Equal(got, []string{unreadImages}) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestTheSearchOfAPDFStopsWithItsContext(t *testing.T) {
	d, err := reader.OpenWithOptions(richPDF(t, func(*reader.Writer, reader.Dict, reader.Dict) {}))
	if err != nil {
		t.Fatal(err)
	}
	if err := new(found).pdf(canceled(), d, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}
