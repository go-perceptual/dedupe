package document

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func readDoc(t *testing.T, data []byte) Document {
	t.Helper()
	d, err := Read(context.Background(), write(t, "f", data), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Two documents that differ only in what is not read have the same text: what
// was not read must be named.
func TestTheUnreadPartsAreNamed(t *testing.T) {
	lines := prose(5, 200)
	word := func(more ...string) []byte {
		return pkg(t, "word/document.xml", "wordprocessingml.document.main+xml",
			`<w:document xmlns:w="`+wordNS+`"><w:body>`+paragraphs(lines)+`</w:body></w:document>`, nil, more...)
	}
	if got := readDoc(t, word()).Unread; len(got) != 0 {
		t.Errorf("nothing unread: %q", got)
	}
	for _, c := range []struct {
		want string
		data []byte
	}{
		{unreadHeaders, word("word/header1.xml", "<h>secret</h>")},
		{unreadHeaders, word("word/footer2.xml", "<h>secret</h>")},
		{unreadComments, word("word/comments.xml", "<c>secret</c>")},
		{unreadComments, word("xl/threadedComments/threadedComment1.xml", "<c/>")},
		{unreadImages, word("word/media/image1.png", "pixels", "word/media/", "")},
		{unreadCharts, word("word/charts/chart1.xml", "<c/>")},
		{unreadDiagrams, word("word/diagrams/data1.xml", "<c/>")},
		{unreadEmbedded, word("word/embeddings/oleObject1.bin", "x")},
		{unreadDrawings, word("xl/drawings/drawing1.xml", "<c/>")},
		{unreadNotes, word("ppt/notesSlides/notesSlide1.xml", "<n/>")},
		{unreadImages, odf(t, "text", lines, "Pictures/1.png", "pixels")},
		{unreadEmbedded, odf(t, "text", lines, "Object 1/content.xml", "<c/>")},
		{unreadHeaders, odf(t, "text", lines, "styles.xml", `<s><header><p>secret</p></header></s>`)},
		{unreadComments, odf(t, "text", lines)}, // the fixture annotates every paragraph
	} {
		if got := readDoc(t, c.data).Unread; !slices.Contains(got, c.want) {
			t.Errorf("%q not in %q", c.want, got)
		}
	}
}

func TestFormulasAreNamedAndThoseWithoutAValueCounted(t *testing.T) {
	cells := func(cell string) []byte {
		var rows strings.Builder
		for _, w := range prose(5, 100) {
			fmt.Fprintf(&rows, `<row><c t="inlineStr"><is><t>%s</t></is></c></row>`, esc(w))
		}
		return pkg(t, "xl/workbook.xml", "spreadsheetml.sheet.main+xml", `<workbook/>`,
			[]string{"worksheet s.xml"},
			"xl/s.xml", "<worksheet><sheetData>"+rows.String()+"<row>"+cell+"</row></sheetData><headerFooter/></worksheet>")
	}
	const none = "1 formulas without a stored value"
	a, b := readDoc(t, cells(`<c><f>SUM(A1:A9)</f></c>`)), readDoc(t, cells(`<c><f>MAX(A1:A9)</f><v></v></c>`))
	want := []string{unreadFormulas, unreadHeaders, none}
	slices.Sort(want[:2])
	if a.Text != b.Text || !slices.Equal(a.Unread, want) || !slices.Equal(b.Unread, want) {
		t.Errorf("%q %q", a.Unread, b.Unread)
	}
	if got := readDoc(t, cells(`<c><f>A1</f><v>3</v></c>`)).Unread; slices.Contains(got, none) || !slices.Contains(got, unreadFormulas) {
		t.Errorf("%q", got)
	}
	ods := odf(t, "spreadsheet", prose(5, 100), "styles.xml",
		`<s xmlns:table="t" xmlns:office="o"><table:table-cell table:formula="of:=1"/><table:table-cell table:formula="of:=2" office:value-type="float"/><notes/></s>`)
	got := readDoc(t, ods).Unread
	for _, w := range []string{unreadFormulas, unreadNotes, none} {
		if !slices.Contains(got, w) {
			t.Errorf("%q not in %q", w, got)
		}
	}
	refusal(t, "damaged styles", "XML", odf(t, "text", prose(5, 100), "styles.xml", "<a><b></a>"), Limits{})
}

// richPDF is one page of text with the given entries added to its page and
// catalog.
func richPDF(t *testing.T, fill func(w *reader.Writer, page, catalog reader.Dict)) []byte {
	t.Helper()
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	font := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"), "BaseFont": reader.Name("Helvetica"), "Encoding": reader.Name("WinAnsiEncoding")})
	content := w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("BT /F1 10 Tf 40 800 Td (" + strings.Join(prose(5, 40), " ") + ") Tj ET")})
	page := reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": content,
		"Resources": reader.Dict{"Font": reader.Dict{"F1": font}}}
	catalog := reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef}
	fill(w, page, catalog)
	ref := w.Add(page)
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{ref}, "Count": reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(595), reader.Integer(842)}})
	out, err := w.Finish(reader.Dict{"Root": w.Add(catalog)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheUnreadPartsOfAPDF(t *testing.T) {
	image := func(w *reader.Writer) reader.Object {
		return w.Add(&reader.Stream{Dict: reader.Dict{"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
			"Width": reader.Integer(1), "Height": reader.Integer(1)}, Raw: []byte{0}})
	}
	xobject := func(page reader.Dict, o reader.Object) {
		page["Resources"].(reader.Dict)["XObject"] = reader.Dict{"X": o}
	}
	annot := func(w *reader.Writer, page reader.Dict, kind string) {
		page["Annots"] = reader.Array{w.Add(reader.Dict{"Type": reader.Name("Annot"), "Subtype": reader.Name(kind)})}
	}
	for name, c := range map[string]struct {
		fill func(w *reader.Writer, page, catalog reader.Dict)
		want []string
	}{
		"plain": {func(*reader.Writer, reader.Dict, reader.Dict) {}, nil},
		"image": {func(w *reader.Writer, p, _ reader.Dict) { xobject(p, image(w)) }, []string{unreadImages}},
		"nested": {func(w *reader.Writer, p, _ reader.Dict) {
			xobject(p, w.Add(&reader.Stream{Dict: reader.Dict{"Subtype": reader.Name("Form"),
				"Resources": reader.Dict{"XObject": reader.Dict{"I": image(w)}}}, Raw: []byte(" ")}))
		}, []string{unreadImages}},
		"comment": {func(w *reader.Writer, p, _ reader.Dict) { annot(w, p, "FreeText") }, []string{unreadAnnotations}},
		"link":    {func(w *reader.Writer, p, _ reader.Dict) { annot(w, p, "Link") }, nil},
		"form": {func(w *reader.Writer, _, c reader.Dict) {
			c["AcroForm"] = reader.Dict{"Fields": reader.Array{w.Add(reader.Dict{"T": reader.Name("name")})}}
		}, []string{unreadForms}},
		"attachment": {func(_ *reader.Writer, _, c reader.Dict) {
			c["Names"] = reader.Dict{"EmbeddedFiles": reader.Dict{"Names": reader.Array{}}}
		}, []string{unreadAttachments}},
	} {
		if got := readDoc(t, richPDF(t, c.fill)).Unread; !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestAPlugInIsSaidToLeaveParts(t *testing.T) {
	d, err := Read(context.Background(), write(t, "f", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")), Limits{}, plugin{text: "x"})
	if err != nil || !slices.Equal(d.Unread, []string{unreadByPlugin}) {
		t.Errorf("%q %v", d.Unread, err)
	}
}

// refusal reads a file that must be refused, and wants the reason to say want.
func refusal(t *testing.T, name, want string, data []byte, l Limits) {
	t.Helper()
	d, err := Read(context.Background(), write(t, "f", data), l)
	var nc *NotCompared
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, want) || d.Text != "" {
		t.Errorf("%s: %d bytes of text, %v, want %q", name, len(d.Text), err, want)
	}
}

func TestRepeatedEntriesAreRefused(t *testing.T) {
	lines := prose(5, 100)
	content := "<a>" + strings.Repeat("x ", 1000) + "</a>"
	refusal(t, "content.xml twice", "two entries named", odf(t, "text", lines, "content.xml", content), Limits{})
	refusal(t, "content.xml many times", "two entries named", zipOf(t, slices.Concat(
		[]string{"mimetype", odfPrefix + "text"}, slices.Repeat([]string{"content.xml", content}, 200))...), Limits{})
	refusal(t, "mimetype twice", "two entries named", odf(t, "text", lines, "mimetype", odfPrefix+"spreadsheet"), Limits{})
	refusal(t, "a docx part", "two entries named",
		pkg(t, "word/d.xml", "wordprocessingml.document.main+xml", "<a/>", nil, "word/d.xml", "<a/>"), Limits{})
	// The same bytes twice are named as they are written.
	refusal(t, "a part written the same way twice", `two entries named "Word/e.xml"`,
		pkg(t, "word/d.xml", "wordprocessingml.document.main+xml", "<a/>", nil, "Word/e.xml", "<a/>", "Word/e.xml", "<a/>"), Limits{})
}

// Each part fits, all of them together do not.
func TestOneExpansionBudgetForAFile(t *testing.T) {
	pad := "<a>" + strings.Repeat(" ", 40<<10) + "</a>"
	data := zipOf(t, "mimetype", odfPrefix+"text", "META-INF/manifest.xml", pad, "content.xml", pad, "styles.xml", pad)
	refusal(t, "three parts", "expands beyond", data, Limits{MaxPartBytes: 64 << 10, MaxExpandedBytes: 100 << 10})
	readDoc(t, data)
}

type panicking struct{}

func (panicking) ReadAt([]byte, int64) (int, error) { panic("boom") }

func TestListingAnArchiveIsBounded(t *testing.T) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	if _, err := w.Create("[Content_Types].xml"); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("n", 60000)
	for i := range maxDirectoryBytes/60000 + 2 {
		if _, err := w.Create(fmt.Sprint(i, long)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	refusal(t, "a huge directory", errDirectoryTooLarge.Error(), b.Bytes(), Limits{})

	_, err := zipFormat(panicking{}, 1000, nil, DefaultLimits())
	var nc *NotCompared
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "crashed") {
		t.Errorf("%v", err)
	}
}
