package document

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/go-ooxml/opc"
)

const odfPrefix = "application/vnd.oasis.opendocument."

// maxDirectoryBytes bounds what is read of an archive to list its entries. A
// document of DefaultLimits().MaxParts entries needs a small part of it.
const maxDirectoryBytes = 8 << 20

// budgetReader refuses to read more than left bytes in all.
type budgetReader struct {
	r    io.ReaderAt
	left int64
}

var errDirectoryTooLarge = errors.New("the directory of the archive is too large")

func (b *budgetReader) ReadAt(p []byte, off int64) (int, error) {
	if b.left -= int64(len(p)); b.left < 0 {
		return 0, errDirectoryTooLarge
	}
	return b.r.ReadAt(p, off)
}

// zipFormat tells a document package from any other ZIP file by its entries,
// without reading the rest of it. It is given untrusted bytes before any other
// bound applies, so it has its own.
func zipFormat(r io.ReaderAt, size int64, head []byte, l Limits) (format string, err error) {
	looks := bytes.Contains(head, []byte("[Content_Types].xml")) || bytes.Contains(head, []byte(odfPrefix))
	defer func() {
		if p := recover(); p != nil {
			format, err = "", refuse("office", "the reader crashed: %v", p)
		}
	}()
	zr, err := zip.NewReader(&budgetReader{r, maxDirectoryBytes}, size)
	if err != nil {
		if looks {
			return "", refuse("office", "damaged package: %v", err)
		}
		return "", ErrNotDocument
	}
	var mime string
	for _, f := range zr.File {
		switch f.Name {
		case "[Content_Types].xml":
			format = "ooxml"
		case "mimetype":
			if mime != "" {
				continue // refused below, with every other repeated name
			}
			if b, err := readEntry(f, 256); err == nil {
				mime = strings.TrimSpace(string(b))
			}
		}
	}
	switch {
	case strings.HasPrefix(mime, odfPrefix):
		format = "opendocument"
		switch strings.TrimSuffix(strings.TrimPrefix(mime, odfPrefix), "-template") {
		case "text":
			format = "odt"
		case "spreadsheet":
			format = "ods"
		case "presentation":
			format = "odp"
		}
	case mime == "application/epub+zip":
		format = "epub"
	}
	if format == "" {
		return "", ErrNotDocument
	}
	if len(zr.File) > l.MaxParts {
		return "", refuse(format, "more than %d parts", l.MaxParts)
	}
	// Two entries of one name are read by one program as the first and by
	// another as the last, and each would be expanded.
	names := make(map[string]bool, len(zr.File))
	parts := make(map[string]bool, len(zr.File))
	for _, f := range zr.File {
		if names[f.Name] {
			return "", refuse(format, "damaged package: two entries named %.80q", f.Name)
		}
		names[f.Name] = true
		// In OOXML, names written differently may still stand for one part.
		// Those of the other formats are entry names, taken as written.
		name := f.Name
		if format == "ooxml" {
			name = entryName(name)
		}
		if parts[name] {
			return "", refuse(format, "damaged package: two entries named %.80q", name)
		}
		parts[name] = true
	}
	if format == "epub" || format == "opendocument" {
		return "", refuse(format, "unsupported format")
	}
	return format, nil
}

// entryName is the part an entry's name stands for, however it was written:
// `\word\Document.xml` and `word//document.xml` are both word/document.xml to
// one reader or another, part names being compared without regard to case.
func entryName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	clean := strings.ToLower(path.Clean("/" + name)[1:])
	if strings.HasSuffix(name, "/") {
		clean += "/" // a directory, which is no part
	}
	return clean
}

// readEntry decompresses one ZIP entry, refusing more than limit bytes.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("a part expands beyond the size limit")
	}
	return b, nil
}

// textBuf collects extracted text up to a limit.
type textBuf struct {
	strings.Builder
	max int
}

var errTooMuchText = errors.New("more text than the limit")

func (t *textBuf) add(s string) error {
	if t.Len()+len(s) > t.max {
		return errTooMuchText
	}
	t.WriteString(s)
	return nil
}

const maxDepth = 256

// walkXML reads one XML part, calling on for every token. It bounds the depth
// and stops when ctx ends.
func walkXML(ctx context.Context, data []byte, on func(tok xml.Token) error) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	for n := 0; ; n++ {
		if n%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			if depth++; depth > maxDepth {
				return errors.New("XML nested too deeply")
			}
		case xml.EndElement:
			depth--
		}
		if err := on(tok); err != nil {
			return err
		}
	}
}

// rules says which elements of a format carry text, by local name.
type rules struct {
	// within are the elements whose character data is text.
	within map[string]bool
	// skip are elements left out with everything inside them.
	skip map[string]bool
	// space are elements that stand for, or end with, white space.
	space map[string]bool
	// note, when set, is shown every element, to name what is not read.
	note func(*found, xml.StartElement)
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

var (
	// Word and PowerPoint: text is in t; a word may be split over several.
	ooxmlRules = rules{
		within: set("t"),
		skip:   set("Fallback", "fld", "rPh"),
		space:  set("p", "br", "cr", "tab"),
		note:   (*found).ooxml,
	}
	odfRules = rules{
		within: set("body"),
		skip:   set("annotation", "tracked-changes", "notes", "note-citation", "page-number", "page-count", "scripts", "forms"),
		space:  set("p", "h", "s", "tab", "line-break", "table-cell"),
	}
)

func (r rules) read(ctx context.Context, data []byte, out *textBuf, u *found) error {
	in, skipped := 0, 0
	return walkXML(ctx, data, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if r.note != nil {
				r.note(u, t)
			}
			if skipped > 0 || r.skip[name] {
				skipped++
				return nil
			}
			if r.within[name] {
				in++
			}
			if r.space[name] {
				return out.add(" ")
			}
		case xml.EndElement:
			name := t.Name.Local
			if skipped > 0 {
				skipped--
				return nil
			}
			if r.within[name] {
				in--
			}
			if r.space[name] {
				return out.add(" ")
			}
		case xml.CharData:
			if in > 0 && skipped == 0 {
				return out.add(string(t))
			}
		}
		return nil
	})
}

func readODF(ctx context.Context, data []byte, l Limits, out *textBuf, u *found) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	u.entries(zr)
	// One budget for everything this file expands to.
	left := l.MaxExpandedBytes
	part := func(f *zip.File) ([]byte, error) {
		b, err := readEntry(f, min(l.MaxPartBytes, left))
		left -= int64(len(b))
		return b, err
	}
	var content, styles []byte
	found := false
	for _, f := range zr.File {
		switch f.Name {
		case "META-INF/manifest.xml":
			m, err := part(f)
			if err != nil {
				return err
			}
			if bytes.Contains(m, []byte("encryption-data")) {
				return errors.New("password required")
			}
		case "content.xml":
			if content, err = part(f); err != nil {
				return err
			}
			found = true
		case "styles.xml":
			// Where headers and footers are. It may be encrypted, so it is
			// looked at only once the manifest has had its say.
			if styles, err = part(f); err != nil {
				return err
			}
		}
	}
	if !found {
		return errors.New("damaged package: no content.xml")
	}
	if err := odfRules.read(ctx, content, out, u); err != nil {
		return err
	}
	for _, p := range [][]byte{content, styles} {
		if len(p) == 0 {
			continue
		}
		if err := u.odf(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// ooxml is an opened Office Open XML package. One is made for each file read.
type ooxml struct {
	pkg  *opc.Package
	main string
	// unread is told what the parts read hold that is not read.
	unread *found
}

// related returns the parts the main part refers to with a relationship whose
// type ends in kind, keyed by relationship id, and the ids in file order.
func (o ooxml) related(kind string) (map[string]string, []string, error) {
	rels, err := o.pkg.Rels(o.main)
	if err != nil {
		return nil, nil, err
	}
	parts := map[string]string{}
	var ids []string
	for _, r := range rels {
		if r.External || !strings.HasSuffix(r.Type, "/"+kind) {
			continue // nothing outside the package is ever fetched
		}
		name, err := o.pkg.Resolve(o.main, r)
		if err != nil {
			return nil, nil, err
		}
		parts[r.ID] = name
		ids = append(ids, r.ID)
	}
	return parts, ids, nil
}

// ordered returns the parts of one kind in the order the main part lists them
// in elements named element.
func (o ooxml) ordered(ctx context.Context, kind, element string) ([]string, error) {
	parts, ids, err := o.related(kind)
	if err != nil {
		return nil, err
	}
	data, err := o.pkg.Part(o.main)
	if err != nil {
		return nil, err
	}
	var listed []string
	err = walkXML(ctx, data, func(tok xml.Token) error {
		if s, ok := tok.(xml.StartElement); ok && s.Name.Local == element {
			for _, a := range s.Attr {
				if a.Name.Local == "id" && strings.Contains(a.Name.Space, "relationships") {
					listed = append(listed, a.Value)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []string
	// Each part once: listing one a million times, or under a million ids, must
	// not read it a million times.
	seen := map[string]bool{}
	for _, id := range append(listed, ids...) {
		if name, ok := parts[id]; ok && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, nil
}

func (o ooxml) readParts(ctx context.Context, names []string, r rules, out *textBuf) error {
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		data, err := o.pkg.Part(n)
		if err != nil {
			return err
		}
		if err := r.read(ctx, data, out, o.unread); err != nil {
			return err
		}
	}
	return nil
}

func readOOXML(ctx context.Context, data []byte, l Limits, out *textBuf, u *found) (string, error) {
	// The archive's own directory: opc leaves out an entry whose name is not a
	// part name.
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "ooxml", err
	}
	u.entries(zr)
	pkg, err := opc.Open(data, opc.Limits{
		MaxPartBytes:         l.MaxPartBytes,
		MaxPackageBytes:      l.MaxFileBytes,
		MaxUncompressedBytes: l.MaxExpandedBytes,
		MaxParts:             l.MaxParts,
		// A sheet has a relationship for each of its external hyperlinks,
		// which are at most one a cell.
		MaxRels: l.MaxCells,
	})
	if err != nil {
		return "ooxml", err
	}
	main, err := pkg.Main()
	if err != nil {
		return "ooxml", err
	}
	if err := u.declared(ctx, pkg); err != nil {
		return "ooxml", err
	}
	o := ooxml{pkg, main, u}
	switch ct := pkg.ContentType(main); {
	case strings.Contains(ct, "wordprocessingml") || strings.Contains(ct, "ms-word"):
		names := []string{main}
		for _, kind := range []string{"footnotes", "endnotes"} {
			parts, ids, err := o.related(kind)
			if err != nil {
				return "docx", err
			}
			for _, id := range ids {
				names = append(names, parts[id])
			}
		}
		return "docx", o.readParts(ctx, names, ooxmlRules, out)
	case strings.Contains(ct, "presentationml") || strings.Contains(ct, "ms-powerpoint"):
		names, err := o.ordered(ctx, "slide", "sldId")
		if err != nil {
			return "pptx", err
		}
		return "pptx", o.readParts(ctx, names, ooxmlRules, out)
	case strings.Contains(ct, "spreadsheetml") || strings.Contains(ct, "ms-excel"):
		return "xlsx", o.readWorkbook(ctx, l, out, u)
	}
	return "ooxml", errors.New("unsupported format")
}

// readWorkbook reads cell by cell and never lays a sheet out as a grid: two
// cells far apart would otherwise ask for billions of empty ones.
func (o ooxml) readWorkbook(ctx context.Context, l Limits, out *textBuf, u *found) error {
	var shared []string
	parts, ids, err := o.related("sharedStrings")
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		data, err := o.pkg.Part(parts[ids[0]])
		if err != nil {
			return err
		}
		item := &textBuf{max: l.MaxText}
		in, skipped := 0, 0
		err = walkXML(ctx, data, func(tok xml.Token) error {
			switch t := tok.(type) {
			case xml.StartElement:
				switch {
				case skipped > 0 || t.Name.Local == "rPh":
					skipped++
				case t.Name.Local == "t":
					in++
				}
			case xml.EndElement:
				switch {
				case skipped > 0:
					skipped--
				case t.Name.Local == "t":
					in--
				case t.Name.Local == "si":
					if len(shared) >= l.MaxCells {
						return errors.New("more shared strings than the cell limit")
					}
					shared = append(shared, item.String())
					item.Reset()
				}
			case xml.CharData:
				if in > 0 && skipped == 0 {
					return item.add(string(t))
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	sheets, err := o.ordered(ctx, "worksheet", "sheet")
	if err != nil {
		return err
	}
	cells := 0
	for _, name := range sheets {
		data, err := o.pkg.Part(name)
		if err != nil {
			return err
		}
		var kind string
		value := &textBuf{max: l.MaxText}
		in, formula := false, false
		err = walkXML(ctx, data, func(tok xml.Token) error {
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "c":
					if cells++; cells > l.MaxCells {
						return errors.New("more cells than the limit")
					}
					kind, formula = "", false
					value.Reset()
					for _, a := range t.Attr {
						if a.Name.Local == "t" {
							kind = a.Value
						}
					}
				case "f":
					formula = true
					u.add(unreadFormulas)
				case "headerFooter":
					u.add(unreadHeaders)
				case "v", "t":
					in = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "v", "t":
					in = false
				case "c":
					s := value.String()
					value.Reset()
					if formula && s == "" {
						u.uncached++
					}
					formula = false
					if kind == "s" {
						i, err := strconv.Atoi(strings.TrimSpace(s))
						if err != nil || i < 0 || i >= len(shared) {
							return nil
						}
						s = shared[i]
					}
					if s == "" {
						return nil
					}
					if err := out.add(s); err != nil {
						return err
					}
					return out.add(" ")
				}
			case xml.CharData:
				if in {
					return value.add(string(t))
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
