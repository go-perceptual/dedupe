package document

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/reader"
)

type kind int

const (
	pdfKind kind = iota
	zipKind
	oleKind
	rtfKind
)

// builtin is one of the formats this package knows.
type builtin struct{ kind kind }

func (b builtin) Match(head []byte) bool {
	switch b.kind {
	case pdfKind:
		// The header may be preceded by a little junk (ISO 32000-1, 7.5.2 and
		// its implementation note), but not by another container's magic.
		return !bytes.HasPrefix(head, []byte("PK")) && bytes.Contains(head[:min(len(head), 1024)], []byte("%PDF-"))
	case zipKind:
		return bytes.HasPrefix(head, []byte("PK\x03\x04"))
	case oleKind:
		return bytes.HasPrefix(head, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"))
	default:
		return bytes.HasPrefix(head, []byte(`{\rtf`))
	}
}

func (b builtin) Format() string {
	return [...]string{"pdf", "office", "legacy office", "rtf"}[b.kind]
}

// Extract makes builtin an Extractor. A ZIP package is taken for an Office
// Open XML one unless zipFormat, which Read calls first, says otherwise.
func (b builtin) Extract(ctx context.Context, data []byte, l Limits) (string, error) {
	text, _, err := b.read(ctx, data, l, b.Format(), &found{})
	return text, err
}

// encryptedPackage is the name of the stream that holds a password protected
// Office Open XML file, as an OLE2 directory spells it.
var encryptedPackage = []byte("E\x00n\x00c\x00r\x00y\x00p\x00t\x00e\x00d\x00P\x00a\x00c\x00k\x00a\x00g\x00e\x00")

// read returns the text and the precise name of the format, and notes in u what
// the file holds that the text does not include.
func (b builtin) read(ctx context.Context, data []byte, l Limits, format string, u *found) (string, string, error) {
	out := &textBuf{max: l.MaxText}
	var err error
	switch b.kind {
	case pdfKind:
		format, err = "pdf", readPDF(ctx, data, l, out, u)
	case zipKind:
		if strings.HasPrefix(format, "od") {
			err = readODF(ctx, data, l, out, u)
		} else {
			format, err = readOOXML(ctx, data, l, out, u)
		}
	case oleKind:
		if bytes.Contains(data, encryptedPackage) {
			return "", "office", errors.New("password required")
		}
		return "", "legacy office", errors.New("unsupported format (legacy .doc, .xls, .ppt or other OLE2 file): exact duplicates only")
	default:
		return "", "rtf", errors.New("unsupported format")
	}
	return out.String(), format, err
}

// decodeBudget is what the filters of one PDF may produce in total.
func decodeBudget(l Limits) reader.DecodeBudget {
	var total int64
	return reader.DecodeBudget{
		Limit: l.MaxPartBytes,
		Charge: func(n int64) error {
			if total += n; total > l.MaxExpandedBytes {
				return errors.New("the file expands beyond the size limit")
			}
			return nil
		},
	}
}

func readPDF(ctx context.Context, data []byte, l Limits, out *textBuf, u *found) error {
	d, err := reader.OpenWithOptions(data, reader.WithDecodeBudget(decodeBudget(l)))
	if errors.Is(err, reader.ErrWrongPassword) {
		return errors.New("password required")
	}
	if err != nil {
		return err
	}
	pages := d.PageCount()
	if pages > l.MaxPages {
		return errors.New("more pages than the limit")
	}
	for i := 1; i <= pages; i++ {
		runs, err := extract.RunsContext(ctx, d, i)
		if err != nil {
			return err
		}
		for _, r := range runs {
			if r.Unreadable {
				return errors.New("unreadable text (a font does not say which characters its codes are)")
			}
		}
		if err := out.add(joinHyphens(extract.Assemble(runs)) + "\n"); err != nil {
			return err
		}
	}
	return u.pdf(ctx, d, pages)
}

// joinHyphens puts back together the words a layout broke at a line end: a
// hyphen between a letter and, on the next line, a lower case letter.
func joinHyphens(s string) string {
	lines := strings.Split(s, "\n")
	var b strings.Builder
	for i, line := range lines {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if head, ok := strings.CutSuffix(line, "-"); ok && i+1 < len(lines) && head != "" {
			last := []rune(head)
			next := []rune(strings.TrimSpace(lines[i+1]))
			if len(next) > 0 && unicode.IsLetter(last[len(last)-1]) && unicode.IsLower(next[0]) {
				b.WriteString(head)
				continue
			}
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}
