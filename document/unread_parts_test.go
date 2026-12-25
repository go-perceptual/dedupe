package document

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/go-ooxml/opc"
	"github.com/go-pdfkit/reader"
)

// A part is what the package declares it to be, not what it is called.
func TestPartsAreFoundByWhatTheyAreDeclaredToBe(t *testing.T) {
	lines := prose(5, 200)
	word := func(body string, rels []string, more ...string) []byte {
		return pkg(t, "word/document.xml", "wordprocessingml.document.main+xml",
			`<w:document xmlns:w="`+wordNS+`"><w:body>`+paragraphs(lines)+body+`</w:body></w:document>`, rels, more...)
	}
	typed := func(part, ct string) []byte {
		data := strings.Replace(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="`+ctMain+`wordprocessingml.document.main+xml"/><Override PartName="/PART" ContentType="CT"/></Types>`, "PART", part, 1)
		return zipOf(t,
			"[Content_Types].xml", strings.Replace(data, "CT\"/></Types>", ct+"\"/></Types>", 1),
			"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+relNS+`/officeDocument" Target="word/document.xml"/></Relationships>`,
			"word/document.xml", `<w:document xmlns:w="`+wordNS+`"><w:body>`+paragraphs(lines)+`</w:body></w:document>`,
			part, "<x/>")
	}
	for name, c := range map[string]struct {
		want string
		data []byte
	}{
		"an image elsewhere":   {unreadImages, word("", []string{"image pics/a.bin"}, "word/pics/a.bin", "x")},
		"media at the root":    {unreadImages, word("", nil, "media/a.png", "x")},
		"a doubled slash":      {unreadImages, word("", nil, "word//media/x.png", "x")},
		"a header by another":  {unreadHeaders, word("", []string{"header hdr1.xml"}, "word/hdr1.xml", "<h/>")},
		"a typed header":       {unreadHeaders, typed("word/hdr1.xml", ctMain+"wordprocessingml.header+xml")},
		"a typed image":        {unreadImages, typed("word/a.dat", "image/png")},
		"typed sound":          {unreadMedia, typed("word/a.dat", "audio/mpeg")},
		"a tracked deletion":   {unreadDeletions, word(`<w:p><w:del><w:r><w:delText>gone</w:delText></w:r></w:del></w:p>`, nil)},
		"a tracked move":       {unreadDeletions, word(`<w:p><w:moveFrom/></w:p>`, nil)},
		"a symbol":             {unreadSymbols, word(`<w:p><w:r><w:sym w:char="F0FE"/></w:r></w:p>`, nil)},
		"odf tracked changes":  {unreadDeletions, odf(t, "text", lines)}, // the fixture holds one
		"an odf image":         {unreadImages, odf(t, "text", lines, "styles.xml", `<s><image/></s>`)},
		"an odf object":        {unreadEmbedded, odf(t, "text", lines, "styles.xml", `<s><object-ole/></s>`)},
		"an odf upper picture": {unreadImages, odf(t, "text", lines, `PICTURES\1.png`, "x")},
	} {
		if got := readDoc(t, c.data).Unread; !slices.Contains(got, c.want) {
			t.Errorf("%s: %q not in %q", name, c.want, got)
		}
	}
	// A sym of another vocabulary is not a character left out.
	if got := readDoc(t, word(`<m:sym xmlns:m="m"/>`, nil)).Unread; len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestInlineImagesAndLooseWidgetsOfAPDF(t *testing.T) {
	const inline = "BI /W 1 /H 1 /CS /G /BPC 8 ID x EI"
	stream := func(w *reader.Writer, s string) reader.Object {
		return w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte(s)})
	}
	form := func(w *reader.Writer, s string) reader.Object {
		return w.Add(&reader.Stream{Dict: reader.Dict{"Subtype": reader.Name("Form")}, Raw: []byte(s)})
	}
	for name, c := range map[string]struct {
		fill func(w *reader.Writer, page, catalog reader.Dict)
		want []string
	}{
		"in the page": {func(w *reader.Writer, p, _ reader.Dict) {
			p["Contents"] = reader.Array{p["Contents"], stream(w, inline)}
		}, []string{unreadImages}},
		"in a form": {func(w *reader.Writer, p, _ reader.Dict) {
			x := form(w, inline)
			p["Resources"].(reader.Dict)["XObject"] = reader.Dict{"A": x, "B": x}
		}, []string{unreadImages}},
		"the letters only": {func(w *reader.Writer, p, _ reader.Dict) {
			p["Resources"].(reader.Dict)["XObject"] = reader.Dict{"A": form(w, "(BI) Tj")}
		}, nil},
		"a widget alone": {func(w *reader.Writer, p, _ reader.Dict) {
			p["Annots"] = reader.Array{w.Add(reader.Dict{"Type": reader.Name("Annot"), "Subtype": reader.Name("Widget")})}
		}, []string{unreadForms}},
	} {
		if got := readDoc(t, richPDF(t, c.fill)).Unread; !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A relationships part that cannot be read leaves what it names unknown.
func TestDamagedRelationshipsAreRefused(t *testing.T) {
	data := pkg(t, "word/document.xml", "wordprocessingml.document.main+xml", "<a/>", nil,
		"word/other.xml", "<a/>", "word/_rels/other.xml.rels", "<Relationships><a></b>")
	refusal(t, "damaged rels", "XML", data, Limits{})
}

func TestALookForDeclaredPartsStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var u found
	out := &textBuf{max: 1}
	if _, err := readOOXML(context.Background(), []byte("not a zip"), DefaultLimits(), out, &u); err == nil {
		t.Error("what is not an archive is not a package")
	}
	if _, err := readOOXML(ctx, docx(t, []string{"a"}), DefaultLimits(), out, &u); err == nil {
		t.Error("a cancelled read is not a read")
	}
	// The look itself stops, not only the text read after it.
	p, err := opc.Open(docx(t, []string{"a"}), opc.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := u.declared(ctx, p); !errors.Is(err, context.Canceled) {
		t.Errorf("declared: %v", err)
	}
}

// A content type list that cannot be read is an error, not a crash.
func TestADamagedContentTypeListIsAnError(t *testing.T) {
	defer func() {
		if p := recover(); p != nil {
			t.Error("crashed:", p)
		}
	}()
	data := zipOf(t, "[Content_Types].xml", "<Types></x>", "word/document.xml", "<a/>")
	var u found
	_, err := readOOXML(context.Background(), data, DefaultLimits(), &textBuf{max: 1}, &u)
	if err == nil || !strings.Contains(err.Error(), "[Content_Types].xml") {
		t.Error(err)
	}
}

// What the main part refers to must be followable, or the file is not compared.
func TestAMainPartThatCannotBeFollowedIsRefused(t *testing.T) {
	// The main part is not there and its relationships are damaged: the
	// latter is what is said, and no part's own look comes across it.
	gone := zipOf(t,
		"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/gone.xml" ContentType="`+ctMain+`wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+relNS+`/officeDocument" Target="word/gone.xml"/></Relationships>`,
		"word/_rels/gone.xml.rels", "<Relationships><a></b>")
	refusal(t, "damaged rels of an absent part", "gone.xml.rels", gone, Limits{})
	outside := pkg(t, "ppt/presentation.xml", "presentationml.presentation.main+xml",
		`<p:presentation xmlns:p="p"/>`, []string{"slide ../../../out.xml"})
	refusal(t, "a slide outside the package", "not inside the package", outside, Limits{})
}

func TestAStreamWithoutAnImageIsNotTakenApart(t *testing.T) {
	d, err := reader.Open(richPDF(t, func(*reader.Writer, reader.Dict, reader.Dict) {}))
	if err != nil {
		t.Fatal(err)
	}
	content := []byte(strings.Repeat("0 0 m 1 1 l S\n", 100))
	var u found
	if n := testing.AllocsPerRun(10, func() { u.inline(d, content) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

// One name written two ways is one name.
func TestAnEntryWrittenTwoWaysIsRefused(t *testing.T) {
	lines := prose(5, 100)
	for _, again := range []string{"/word/document.xml", `word\document.xml`, "Word/Document.xml", "word//document.xml", "word/./document.xml"} {
		data := pkg(t, "word/document.xml", "wordprocessingml.document.main+xml",
			`<w:document xmlns:w="`+wordNS+`"><w:body>`+paragraphs(lines)+`</w:body></w:document>`, nil, again, "<a/>")
		refusal(t, again, "two entries named", data, Limits{})
	}
}
