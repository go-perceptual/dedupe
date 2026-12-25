package document

import (
	"slices"
	"strings"
	"testing"
)

// A sheet may link out of the package from more cells than a part usually has
// relationships: that is no reason not to compare the file.
func TestManyHyperlinksAreRead(t *testing.T) {
	var rels strings.Builder
	rels.WriteString("<Relationships>")
	for range 5000 {
		rels.WriteString(`<Relationship Id="h" Type="x/hyperlink" Target="http://x/" TargetMode="External"/>`)
	}
	rels.WriteString("</Relationships>")
	data := pkg(t, "xl/workbook.xml", "spreadsheetml.sheet.main+xml", `<workbook/>`,
		[]string{"worksheet s.xml"},
		"xl/s.xml", `<w><c><v>kept</v></c></w>`,
		"xl/_rels/s.xml.rels", rels.String())
	if got := readDoc(t, data).Text; !strings.Contains(got, "kept") {
		t.Errorf("text %q", got)
	}
	// The number is still bounded, by that of the cells.
	l := DefaultLimits()
	l.MaxCells = 4999
	refusal(t, "more links than cells", "entries", data, l)
}

// Content imported into a Word document is not read, and is said not to be.
func TestImportedContentIsNamed(t *testing.T) {
	data := pkg(t, "word/document.xml", "wordprocessingml.document.main+xml",
		`<document><body><p><t>kept</t></p><altChunk/></body></document>`,
		[]string{"aFChunk chunk.html"}, "word/chunk.html", "<p>gone</p>")
	if got := readDoc(t, data).Unread; !slices.Contains(got, unreadImported) {
		t.Errorf("unread %q", got)
	}
}

func TestACurrencyCodeKeepsItsMinus(t *testing.T) {
	for text, want := range map[string]string{
		"EUR-4500":   "eur - 4500",
		"(USD−2)":    "usd - 2",
		"A: CHF–7":   "a chf - 7",
		"EUR -4500":  "eur - 4500",
		"EUR 4500":   "eur 4500",
		"COVID-19":   "covid 19",
		"XEUR-1":     "xeur 1",
		"top-10":     "top 10",
		"EUR-zone":   "eur zone",
		"é-1 EUR-":   "é 1 eur",
		"A-4500 ABC": "a 4500 abc",
	} {
		if got := strings.Join(Tokens(text), " "); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// Entry names of OpenDocument differ by case; part names of OOXML do not.
func TestOpenDocumentNamesAreComparedAsWritten(t *testing.T) {
	data := odf(t, "text", prose(5, 100), "Pictures/a.png", "a", "Pictures/A.png", "b")
	if got := readDoc(t, data); got.Format != "odt" {
		t.Errorf("format %q", got.Format)
	}
}
