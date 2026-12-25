package document

// Each refusal of this package, one by one. The file sorts first on purpose:
// these run before the tests that would only crash or hang without the refusal.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/go-ooxml/opc"
	"github.com/go-pdfkit/reader"
)

// refused calls f and wants an error that says want. A crash is a failure of
// the test, not of the run.
func refused(t *testing.T, name, want string, f func() error) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("%s: the call crashed: %v", name, p)
		}
	}()
	if err := f(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want %q", name, err, want)
	}
}

// Without the refusal the parser would go on for ever; the context that ends
// after a few questions turns that into a wrong answer.
func TestABrokenPartIsAnErrorNotAWait(t *testing.T) {
	left := 4
	err := walkXML(expiring{context.Background(), &left}, []byte("<a>"), func(xml.Token) error { return nil })
	var syntax *xml.SyntaxError
	if !errors.As(err, &syntax) {
		t.Errorf("%v", err)
	}
}

func TestAnExhaustedReaderSaysSo(t *testing.T) {
	s := &sliceReader{[]byte("ab")}
	p := make([]byte, 8)
	if n, err := s.Read(p); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := s.Read(p); n != 0 || err != io.EOF {
		t.Fatal(n, err)
	}
}

func TestAFileNoReaderMatches(t *testing.T) {
	refused(t, "plain text", ErrNotDocument.Error(), func() error {
		_, _, err := readText(context.Background(), write(t, "f", []byte("just text")), Limits{})
		return err
	})
}

// failing is a file that fails where told to.
type failing struct {
	r    io.Reader
	stat error
}

func (f failing) Read(p []byte) (int, error) { return f.r.Read(p) }
func (f failing) ReadAt([]byte, int64) (int, error) {
	return 0, errors.New("no random access")
}
func (f failing) Close() error { return nil }
func (f failing) Stat() (fs.FileInfo, error) {
	if f.stat != nil {
		return nil, f.stat
	}
	return sized{}, nil
}

type sized struct{ fs.FileInfo }

func (sized) Size() int64 { return 8000 }

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errors.New("the disk is gone") }

func TestAFileThatFailsIsAReadError(t *testing.T) {
	saved := openFile
	t.Cleanup(func() { openFile = saved })
	head := "%PDF-1.7\n" + strings.Repeat(" ", headBytes)
	for name, f := range map[string]failing{
		"no stat":          {r: strings.NewReader(head), stat: errors.New("the disk is gone")},
		"after the header": {r: io.MultiReader(strings.NewReader(head[:headBytes]), broken{})},
	} {
		openFile = func(string) (file, error) { return f, nil }
		refused(t, name, "the disk is gone", func() error {
			_, _, err := readText(context.Background(), "x", Limits{})
			var nc *NotCompared
			if errors.As(err, &nc) {
				return nil // a disk fault is not a property of the document
			}
			return err
		})
	}
	openFile = saved
	_, _, err := readText(context.Background(), t.TempDir()+"/absent", Limits{})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

func TestAnExtractorMaySayItIsNoDocument(t *testing.T) {
	_, _, err := readText(context.Background(), write(t, "f", []byte("\xd0\xcf")), Limits{}, plugin{err: ErrNotDocument})
	if err != ErrNotDocument {
		t.Errorf("%v", err)
	}
}

func TestEveryDamageToAPackageIsRefused(t *testing.T) {
	ctx := context.Background()
	lim := DefaultLimits()
	junk := []byte("not a zip file at all")
	refused(t, "not a zip", ErrNotDocument.Error(), func() error {
		_, err := zipFormat(bytes.NewReader(junk), int64(len(junk)), junk, lim)
		return err
	})

	stored := func() []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		f, err := w.CreateHeader(&zip.FileHeader{Name: "a", Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(f, "payload")
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	open := func(data []byte) *zip.File {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		return zr.File[0]
	}
	unknown := open(stored())
	unknown.Method = 99
	refused(t, "unknown method", "algorithm", func() error {
		_, err := readEntry(unknown, 100)
		return err
	})
	corrupt := bytes.Replace(stored(), []byte("payload"), []byte("PAYLOAD"), 1)
	refused(t, "corrupt entry", "checksum", func() error {
		_, err := readEntry(open(corrupt), 100)
		return err
	})

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	refused(t, "cancelled", context.Canceled.Error(), func() error {
		return walkXML(cancelled, []byte("<a/>"), func(xml.Token) error { return nil })
	})

	odfOf := func(data []byte) func() error {
		return func() error { return readODF(ctx, data, lim, &textBuf{max: lim.MaxText}, &found{}) }
	}
	refused(t, "odf not a zip", "zip", odfOf(junk))

	ooxmlOf := func(data []byte, l Limits) func() error {
		return func() error {
			_, err := readOOXML(ctx, data, l, &textBuf{max: l.MaxText}, &found{})
			return err
		}
	}
	const (
		wordRels  = "word/_rels/d.xml.rels"
		slideRels = "ppt/_rels/p.xml.rels"
		bookRels  = "xl/_rels/b.xml.rels"
		badXML    = "<a><b></a>"
	)
	word := func(rels []string, more ...string) []byte {
		return pkg(t, "word/d.xml", "wordprocessingml.document.main+xml", "<a/>", rels, more...)
	}
	slides := func(body string, rels []string, more ...string) []byte {
		return pkg(t, "ppt/p.xml", "presentationml.presentation.main+xml", body, rels, more...)
	}
	book := func(body string, rels []string, more ...string) []byte {
		return pkg(t, "xl/b.xml", "spreadsheetml.sheet.main+xml", body, rels, more...)
	}
	cells := func(sheet string, l Limits) func() error {
		return ooxmlOf(book("<w/>", []string{"worksheet s.xml"}, "xl/s.xml", sheet), l)
	}
	strs := func(sst string, l Limits) func() error {
		return ooxmlOf(book("<w/>", []string{"sharedStrings t.xml"}, "xl/t.xml", sst), l)
	}
	few := lim
	few.MaxCells = 2
	for _, c := range []struct {
		name, want string
		f          func() error
	}{
		{"not a package", "zip", ooxmlOf(junk, lim)},
		{"no main part", "no main part", ooxmlOf(zipOf(t, "[Content_Types].xml", "<Types/>"), lim)},
		{"word rels", wordRels, ooxmlOf(word(nil, wordRels, "<"), lim)},
		{"footnotes without a target", "no target", ooxmlOf(word([]string{"footnotes "}), lim)},
		{"footnotes missing", "no part", ooxmlOf(word([]string{"footnotes f.xml"}), lim)},
		{"footnotes broken", "XML", ooxmlOf(word([]string{"footnotes f.xml"}, "word/f.xml", badXML), lim)},
		{"presentation rels", slideRels, ooxmlOf(slides("<a/>", nil, slideRels, "<"), lim)},
		{"presentation broken", "XML", ooxmlOf(slides(badXML, nil), lim)},
		{"workbook rels", bookRels, ooxmlOf(book("<a/>", nil, bookRels, "<"), lim)},
		{"strings without a target", "no target", ooxmlOf(book("<w/>", []string{"sharedStrings "}), lim)},
		{"strings missing", "no part", ooxmlOf(book("<w/>", []string{"sharedStrings t.xml"}), lim)},
		{"strings broken", "XML", strs(badXML, lim)},
		{"too many strings", "more shared strings than the cell limit", strs("<sst><si/><si/><si/></sst>", few)},
		{"workbook broken", "XML", ooxmlOf(book(badXML, nil), lim)},
		{"sheet missing", "no part", ooxmlOf(book("<w/>", []string{"worksheet s.xml"}), lim)},
		{"too many cells", "more cells than the limit", cells("<w><c/><c/><c/></w>", few)},
	} {
		refused(t, c.name, c.want, c.f)
	}

	// The list of slides is read from the main part, which may not be there.
	o := func(data []byte, main string) ooxml {
		p, err := opc.Open(data, opc.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		return ooxml{p, main, nil}
	}
	refused(t, "main part missing", "no part", func() error {
		_, err := o(zipOf(t, "a", "b"), "p.xml").ordered(ctx, "slide", "sldId")
		return err
	})
}

// What separates words, and what an empty cell adds: nothing.
func TestTheTextIsExactlyThis(t *testing.T) {
	ctx := context.Background()
	out := &textBuf{max: 100}
	if err := ooxmlRules.read(ctx, []byte("<p><t>a</t></p>"), out, &found{}); err != nil || out.String() != " a " {
		t.Errorf("%q %v", out.String(), err)
	}
	p, err := opc.Open(pkg(t, "xl/b.xml", "spreadsheetml.sheet.main+xml", "<w/>", []string{"worksheet s.xml"},
		"xl/s.xml", "<w><c/><c><v>a</v></c><c><v></v></c></w>"), opc.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	out = &textBuf{max: 100}
	if err := (ooxml{p, "xl/b.xml", nil}).readWorkbook(ctx, DefaultLimits(), out, &found{}); err != nil || out.String() != "a " {
		t.Errorf("%q %v", out.String(), err)
	}
}

func TestAPDFThatExpandsInTotalIsRefused(t *testing.T) {
	b := decodeBudget(Limits{MaxExpandedBytes: 10})
	if err := b.Charge(10); err != nil {
		t.Fatal(err)
	}
	refused(t, "past the total", "expands beyond the size limit", func() error { return b.Charge(1) })
}

func TestAPDFThatCannotBeReadIsRefused(t *testing.T) {
	read := func(data []byte) func() error {
		return func() error {
			l := DefaultLimits()
			return readPDF(context.Background(), data, l, &textBuf{max: l.MaxText}, &found{})
		}
	}
	refused(t, "nothing but a header", "reader", read([]byte("%PDF-1.7\nnothing else")))

	// A font of two-byte codes which does not say which characters they are.
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	descendant := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("CIDFontType2"), "BaseFont": reader.Name("X")})
	font := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type0"), "BaseFont": reader.Name("X"),
		"Encoding": reader.Name("Identity-H"), "DescendantFonts": reader.Array{descendant}})
	content := w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("BT /F1 10 Tf 40 800 Td <00410042> Tj ET")})
	page := w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": content,
		"Resources": reader.Dict{"Font": reader.Dict{"F1": font}}})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	data, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	refused(t, "unreadable", "unreadable text", read(data))
}
