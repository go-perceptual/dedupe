package find

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-perceptual/dedupe/document"
)

// words is deterministic prose over a large vocabulary.
func words(seed uint64, n int) []string {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]string, n)
	for i := range out {
		out[i] = "w" + strconv.FormatUint(r.Uint64N(100000), 36) + "x"
	}
	return out
}

// writeODT writes an OpenDocument text holding one paragraph.
func writeODT(t *testing.T, path, text string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, part := range [][2]string{
		{"mimetype", "application/vnd.oasis.opendocument.text"},
		{"content.xml", `<d xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><text:p>` + text + `</text:p></office:body></d>`},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: part[0], Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(part[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, path, buf.Bytes())
}

func writeBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func names(files ...File) (out []string) {
	for _, f := range files {
		out = append(out, filepath.Base(f.Path))
	}
	slices.Sort(out)
	return
}

func TestIdenticalFilesOfAnyKindAreDuplicates(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"a.bin": strings.Repeat("A", 3000), "b.bin": strings.Repeat("A", 3000), "c.bin": strings.Repeat("B", 3000),
		"alone": strings.Repeat("C", 4000),
	} {
		writeBytes(t, filepath.Join(dir, name), []byte(body))
	}
	for _, exactOnly := range []bool{true, false} {
		o := DefaultOptions()
		o.ExactOnly = exactOnly
		res, err := Find(context.Background(), []string{dir}, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Exact) != 1 || !slices.Equal(names(res.Exact[0].Files...), []string{"a.bin", "b.bin"}) || res.NotMedia != 4 {
			t.Errorf("exactOnly=%v: %+v", exactOnly, res)
		}
	}
}

// A format the classifier refuses is still a file with bytes: the refusal is
// reported and the file is still compared exactly.
func TestAClassifyErrorDoesNotRemoveAFileFromExactDuplicates(t *testing.T) {
	saved := classify
	t.Cleanup(func() { classify = saved })
	classify = func(string) (Kind, error) { return KindOther, errors.New("unsupported format") }

	dir := t.TempDir()
	writeBytes(t, filepath.Join(dir, "a.avif"), []byte(strings.Repeat("A", 3000)))
	writeBytes(t, filepath.Join(dir, "b.avif"), []byte(strings.Repeat("A", 3000)))
	for _, exactOnly := range []bool{true, false} {
		o := DefaultOptions()
		o.ExactOnly = exactOnly
		res, err := Find(context.Background(), []string{dir}, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Exact) != 1 || !slices.Equal(names(res.Exact[0].Files...), []string{"a.avif", "b.avif"}) ||
			len(res.ReadErrors) != 2 || res.NotMedia != 0 {
			t.Errorf("exactOnly=%v: %+v", exactOnly, res)
		}
	}
	// A file that cannot be opened is one error, not a candidate.
	_, _, unclassified, errs := classifyAll(context.Background(), []File{{Path: filepath.Join(dir, "absent")}}, 1)
	if len(unclassified) != 0 || len(errs) != 1 {
		t.Errorf("%v %v", unclassified, errs)
	}
}

func TestDocumentsAreComparedByTheirText(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	base := words(1, 600)
	text := strings.Join(base, " ")
	writeODT(t, at("a.odt"), text)
	writeODT(t, at("b.odt"), strings.ToUpper(text))
	writeODT(t, at("c.odt"), strings.ToUpper(text)) // identical bytes to b
	writeODT(t, at("part.odt"), strings.Join(base[:150], " "))
	writeODT(t, at("short.odt"), "a few words only"+strings.Repeat(" ", 1200))
	writeODT(t, at("empty.odt"), strings.Repeat(" ", 1200))
	writeBytes(t, at("old.doc"), append([]byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"), make([]byte, 2000)...))
	other := strings.Join(words(2, 600), " ")
	writeODT(t, at("x.odt"), other+" total 100")
	writeODT(t, at("y.odt"), other+" total 200")

	o := DefaultOptions()
	o.Workers = 2
	res, err := Find(context.Background(), []string{dir}, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ReadErrors) != 0 {
		t.Fatal(res.ReadErrors)
	}
	if len(res.Exact) != 1 || !slices.Equal(names(res.Exact[0].Files...), []string{"b.odt", "c.odt"}) {
		t.Errorf("exact: %+v", res.Exact)
	}
	// Alike is not identical: neither a nor b is in Exact with the other.
	if len(res.SameText) != 1 || !slices.Equal(names(res.SameText[0].Files...), []string{"a.odt", "b.odt"}) || len(res.SameText[0].Unread) != 2 {
		t.Errorf("same text: %+v", res.SameText)
	}
	// a and b have the same text, so the extract is paired with one of them.
	if len(res.Contained) != 1 || filepath.Base(res.Contained[0].A.Path) != "part.odt" {
		t.Errorf("contained: %+v", res.Contained)
	}
	if len(res.Similar) != 1 || !slices.Equal(names(res.Similar[0].A, res.Similar[0].B), []string{"x.odt", "y.odt"}) {
		t.Fatalf("similar: %+v", res.Similar)
	}
	if c := res.Similar[0].Changes; len(c) != 1 || c[0] != (document.Change{A: "total 100", B: "total 200"}) {
		t.Errorf("changes: %+v", c)
	}
	reasons := map[string]string{}
	for _, n := range res.NotCompared {
		reasons[filepath.Base(n.Path)] = n.Reason
	}
	for name, want := range map[string]string{"short.odt": "too little text", "empty.odt": "no text", "old.doc": "exact duplicates only"} {
		if !strings.Contains(reasons[name], want) {
			t.Errorf("%s: %q", name, reasons[name])
		}
	}
	if len(reasons) != 3 || res.Hashed[KindDocument] != 5 {
		t.Errorf("not compared %v, compared %d", reasons, res.Hashed[KindDocument])
	}

	o.Only = KindImage
	res, err = Find(context.Background(), []string{dir}, o)
	if err != nil || res.SameText != nil || res.Similar != nil || res.NotCompared != nil || len(res.Exact) != 1 {
		t.Errorf("--only image ran the document pass: %+v, %v", res, err)
	}
	o.Only = KindDocument
	res, err = Find(context.Background(), []string{dir}, o)
	if err != nil || len(res.SameText) != 1 {
		t.Errorf("--only document: %+v, %v", res, err)
	}
}

func TestADocumentThatCannotBeOpenedIsAReadError(t *testing.T) {
	var res Result
	res.Hashed = map[Kind]int{}
	gone := []File{{Path: filepath.Join(t.TempDir(), "absent"), Size: 1}}
	documentPass(context.Background(), gone, DefaultOptions(), nil, &res)
	if len(res.ReadErrors) != 1 || len(res.Hashed) != 0 {
		t.Errorf("%+v", res)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res.ReadErrors = nil
	documentPass(ctx, gone, DefaultOptions(), nil, &res)
	if len(res.ReadErrors) != 0 {
		t.Error("read after cancellation")
	}
}

type legacy struct{ text string }

func (legacy) Match(head []byte) bool { return bytes.HasPrefix(head, []byte("\xd0\xcf")) }
func (legacy) Format() string         { return "doc" }
func (l legacy) Extract(context.Context, []byte, document.Limits) (string, error) {
	return l.text, nil
}

func TestAnExtractorFromTheCallerIsUsed(t *testing.T) {
	dir := t.TempDir()
	writeBytes(t, filepath.Join(dir, "old.doc"), append([]byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"), make([]byte, 2000)...))
	o := DefaultOptions()
	o.Extractors = &[]document.Extractor{legacy{strings.Join(words(3, 100), " ")}}
	res, err := Find(context.Background(), []string{dir}, o)
	if err != nil || len(res.NotCompared) != 0 || res.Hashed[KindDocument] != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

func TestDocumentThresholdsAreValidated(t *testing.T) {
	for _, mutate := range []func(*Options){
		func(o *Options) { o.DocumentResemblance = -0.1 },
		func(o *Options) { o.DocumentContainment = 1.5 },
	} {
		o := DefaultOptions()
		mutate(&o)
		if o.Validate() == nil {
			t.Errorf("accepted %+v", o)
		}
	}
	// Zero means the default, so that Options written before these fields
	// existed stay valid.
	o := DefaultOptions()
	o.DocumentResemblance, o.DocumentContainment = 0, 0
	if err := o.Validate(); err != nil {
		t.Error(err)
	}
}

// deaf is an Extractor that never looks at its context.
type deaf struct {
	calls   atomic.Int32
	release chan struct{}
}

func (d *deaf) Match(head []byte) bool { return bytes.HasPrefix(head, []byte("%deaf")) }
func (d *deaf) Format() string         { return "deaf" }
func (d *deaf) Extract(context.Context, []byte, document.Limits) (string, error) {
	d.calls.Add(1)
	<-d.release
	return "words", nil
}

func TestAScanFinishesWhenNoParserStops(t *testing.T) {
	dir := t.TempDir()
	const files = 12
	for i := range files {
		writeBytes(t, filepath.Join(dir, strconv.Itoa(i)), []byte("%deaf "+strings.Repeat("x", i)))
	}
	d := &deaf{release: make(chan struct{})}
	// The parsers are shared by the whole process: leave one free for the tests
	// that follow. No WaitGroup counted inside Extract can say when, as a parser
	// may not have reached it yet when Find returns. A read that succeeds can.
	defer func() {
		close(d.release)
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		for {
			_, err := document.Read(ctx, filepath.Join(dir, "0"), document.Limits{}, d)
			if err == nil {
				return
			}
			if ctx.Err() != nil {
				t.Error("no parser came back:", err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	o := DefaultOptions()
	o.MinSize = 1
	o.Extractors = &[]document.Extractor{d}
	o.DocumentLimits.Timeout = time.Millisecond
	res, err := Find(context.Background(), []string{dir}, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NotCompared) != files || d.calls.Load() > 4 {
		t.Fatalf("%d not compared, %d parsers started: %v", len(res.NotCompared), d.calls.Load(), res.NotCompared)
	}
}
