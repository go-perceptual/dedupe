package document

import (
	"archive/zip"
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// Fixtures are generated, never committed: none of them is a binary in git.

func zipOf(t testing.TB, parts ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i+1 < len(parts); i += 2 {
		f, err := w.Create(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(parts[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const (
	relNS  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	wordNS = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	ctMain = "application/vnd.openxmlformats-officedocument."
)

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func pkg(t testing.TB, mainName, mainType, body string, rels []string, more ...string) []byte {
	t.Helper()
	var r strings.Builder
	for i, rel := range rels {
		kind, target, _ := strings.Cut(rel, " ")
		fmt.Fprintf(&r, `<Relationship Id="rId%d" Type="%s/%s" Target="%s"/>`, i+1, relNS, kind, target)
	}
	dir, base := filepath.Split(mainName)
	return zipOf(t, append([]string{
		"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/` + mainName + `" ContentType="` + ctMain + mainType + `"/></Types>`,
		"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + relNS + `/officeDocument" Target="` + mainName + `"/></Relationships>`,
		mainName, body,
		dir + "_rels/" + base + ".rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + r.String() + `</Relationships>`,
	}, more...)...)
}

func paragraphs(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		// Two runs, so that a word split over runs is exercised.
		half := len(l) / 2
		for half > 0 && half < len(l) && l[half]&0xc0 == 0x80 {
			half++
		}
		fmt.Fprintf(&b, `<w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, esc(l[:half]), esc(l[half:]))
	}
	return b.String()
}

func docx(t testing.TB, lines []string) []byte {
	return pkg(t, "word/document.xml", "wordprocessingml.document.main+xml",
		`<w:document xmlns:w="`+wordNS+`"><w:body>`+paragraphs(lines)+`</w:body></w:document>`,
		[]string{"footnotes footnotes.xml"},
		"word/footnotes.xml", `<w:footnotes xmlns:w="`+wordNS+`"><w:footnote><w:p><w:r><w:t>footnoteword</w:t></w:r></w:p></w:footnote></w:footnotes>`)
}

func pptx(t testing.TB, slides [][]string) []byte {
	var ids strings.Builder
	var rels, more []string
	for i, s := range slides {
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, i+1)
		rels = append(rels, fmt.Sprintf("slide slides/slide%d.xml", i+1))
		var b strings.Builder
		for _, l := range s {
			fmt.Fprintf(&b, `<a:p><a:r><a:t>%s</a:t></a:r><a:fld><a:t>7</a:t></a:fld></a:p>`, esc(l))
		}
		more = append(more, fmt.Sprintf("ppt/slides/slide%d.xml", i+1),
			`<p:sld xmlns:p="p" xmlns:a="a">`+b.String()+`</p:sld>`)
	}
	return pkg(t, "ppt/presentation.xml", "presentationml.presentation.main+xml",
		`<p:presentation xmlns:p="p" xmlns:r="`+relNS+`"><p:sldIdLst>`+ids.String()+`</p:sldIdLst></p:presentation>`,
		rels, more...)
}

// xlsx puts the words of each line in cells, alternating a shared string, an
// inline one and a plain value.
func xlsx(t testing.TB, lines []string) []byte {
	var shared, rows strings.Builder
	n := 0
	for r, l := range lines {
		fmt.Fprintf(&rows, `<row r="%d">`, r+1)
		for i, w := range strings.Fields(l) {
			switch i % 3 {
			case 0:
				fmt.Fprintf(&shared, `<si><t>%s</t><rPh><t>phonetic</t></rPh></si>`, esc(w))
				fmt.Fprintf(&rows, `<c t="s"><v>%d</v></c>`, n)
				n++
			case 1:
				fmt.Fprintf(&rows, `<c t="inlineStr"><is><t>%s</t></is></c>`, esc(w))
			default:
				fmt.Fprintf(&rows, `<c t="str"><f>A1&amp;B1</f><v>%s</v></c>`, esc(w))
			}
		}
		rows.WriteString(`<c t="s"><v>999999</v></c><c/></row>`)
	}
	return pkg(t, "xl/workbook.xml", "spreadsheetml.sheet.main+xml",
		`<workbook xmlns:r="`+relNS+`"><sheets><sheet name="a" r:id="rId1"/></sheets></workbook>`,
		[]string{"worksheet worksheets/sheet1.xml", "sharedStrings sharedStrings.xml"},
		"xl/worksheets/sheet1.xml", `<worksheet><sheetData>`+rows.String()+`</sheetData></worksheet>`,
		"xl/sharedStrings.xml", `<sst>`+shared.String()+`</sst>`)
}

func odf(t testing.TB, sub string, lines []string, more ...string) []byte {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(`<text:p>` + strings.ReplaceAll(esc(l), " ", `<text:s/>`) + `<office:annotation><text:p>hidden</text:p></office:annotation></text:p>`)
	}
	return zipOf(t, append([]string{
		"mimetype", odfPrefix + sub,
		"content.xml", `<office:document-content xmlns:office="o" xmlns:text="t"><office:styles>nostyle</office:styles><office:body><office:text><text:tracked-changes><text:p>deleted</text:p></text:tracked-changes>` + b.String() + `</office:text></office:body></office:document-content>`,
	}, more...)...)
}

// pdf lays lines out on pages of 50 lines in Helvetica, wrapping at width
// characters as an export would.
func pdf(t testing.TB, lines []string, width int, password string) []byte {
	t.Helper()
	var wrapped []string
	for _, l := range lines {
		cur := ""
		for _, w := range strings.Fields(l) {
			if cur != "" && len(cur)+1+len(w) > width {
				wrapped, cur = append(wrapped, cur), ""
			}
			cur = strings.TrimSpace(cur + " " + w)
		}
		wrapped = append(wrapped, cur)
	}
	w := reader.NewWriter("1.7")
	if password != "" {
		w.Encrypt(reader.Encryption{UserPassword: password})
	}
	pagesRef := w.Reserve()
	font := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"), "BaseFont": reader.Name("Helvetica"), "Encoding": reader.Name("WinAnsiEncoding")})
	var kids reader.Array
	for i := 0; i == 0 || i < len(wrapped); i += 50 {
		var c strings.Builder
		c.WriteString("BT /F1 10 Tf 40 800 Td 14 TL\n")
		for _, l := range wrapped[i:min(i+50, len(wrapped))] {
			fmt.Fprintf(&c, "(%s) Tj T*\n", strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(l))
		}
		c.WriteString("ET")
		content := w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte(c.String())})
		kids = append(kids, w.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": content,
			"Resources": reader.Dict{"Font": reader.Dict{"F1": font}}}))
	}
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": kids, "Count": reader.Integer(len(kids)),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(595), reader.Integer(842)}})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t testing.TB, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// prose returns n words of made-up text, in sentences, drawn from a vocabulary
// of 2000 words with the frequent ones much more frequent.
func prose(seed uint64, n int) []string {
	r := rand.New(rand.NewPCG(seed, 1))
	z := rand.NewZipf(r, 1.1, 2, 1999)
	syll := []string{"ba", "ce", "di", "fo", "gu", "la", "me", "ni", "po", "ru", "sa", "te", "vi", "zo"}
	word := func(i uint64) string {
		return syll[i%14] + syll[i/14%14] + syll[i/196%14]
	}
	var lines, cur []string
	for range n {
		cur = append(cur, word(z.Uint64()))
		if len(cur) == 12 {
			lines, cur = append(lines, strings.Join(cur, " ")+"."), nil
		}
	}
	if cur != nil {
		lines = append(lines, strings.Join(cur, " ")+".")
	}
	return lines
}

// invoice is one of many produced from a single template: the same wording
// around a different customer, number, date and amounts.
func invoice(customer string, number, day, amount int) []string {
	return []string{
		"Invoice number 2026-" + fmt.Sprint(number) + " issued on " + fmt.Sprint(day) + " November 2026",
		"Billed to " + customer,
		"Northwind Supplies, 12 Harbour Street, 44000 Nantes, registration 512 334 901",
		"Thank you for your order. The goods listed below were delivered in full and in good condition.",
		"Description of the goods: office consumables and accessories as agreed in the framework contract.",
		"Net amount " + fmt.Sprint(amount) + " EUR, value added tax at 20 percent " + fmt.Sprint(amount/5) + " EUR, total due " + fmt.Sprint(amount+amount/5) + " EUR",
		"Payment is due within 30 days of the date of this invoice by bank transfer to the account printed below.",
		"Late payment incurs interest at three times the legal rate and a fixed recovery charge of 40 EUR.",
		"No discount is granted for early payment. Goods remain our property until payment has been received in full.",
		"Please quote the invoice number with your transfer. Questions may be addressed to our accounts department.",
		"Bank account IBAN FR76 3000 4000 0312 3456 7890 143, BIC BNPAFRPPXXX",
	}
}
