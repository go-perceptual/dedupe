// Package document reads the text of office documents and PDF files and finds
// the ones that say the same thing.
//
// Every input is untrusted. A file is read and never modified, nothing it
// references is fetched, every expansion is bounded, and a file that cannot be
// compared is reported as such with the reason: it is never silently counted as
// having no duplicate.
package document

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"
)

// Limits bounds what reading one file may cost.
type Limits struct {
	// MaxFileBytes is the largest file read.
	MaxFileBytes int64
	// MaxPartBytes is the largest single decompressed part of a package, or
	// output of a PDF filter.
	MaxPartBytes int64
	// MaxExpandedBytes is the most one file may decompress to in total.
	MaxExpandedBytes int64
	// MaxParts is the most entries a ZIP package may have.
	MaxParts int
	// MaxPages is the most pages of a PDF read.
	MaxPages int
	// MaxCells is the most spreadsheet cells read.
	MaxCells int
	// MaxText is the most bytes of extracted text.
	MaxText int
	// Timeout is the longest one file may take.
	Timeout time.Duration
}

// DefaultLimits returns the bounds Read applies when a field is zero.
func DefaultLimits() Limits {
	return Limits{
		MaxFileBytes:     64 << 20,
		MaxPartBytes:     32 << 20,
		MaxExpandedBytes: 128 << 20,
		MaxParts:         8192,
		MaxPages:         2000,
		MaxCells:         1 << 20,
		MaxText:          8 << 20,
		Timeout:          30 * time.Second,
	}
}

func (l Limits) orDefaults() Limits {
	d := DefaultLimits()
	set := func(p *int64, v int64) {
		if *p <= 0 {
			*p = v
		}
	}
	setInt := func(p *int, v int) {
		if *p <= 0 {
			*p = v
		}
	}
	set(&l.MaxFileBytes, d.MaxFileBytes)
	set(&l.MaxPartBytes, d.MaxPartBytes)
	set(&l.MaxExpandedBytes, d.MaxExpandedBytes)
	setInt(&l.MaxParts, d.MaxParts)
	setInt(&l.MaxPages, d.MaxPages)
	setInt(&l.MaxCells, d.MaxCells)
	setInt(&l.MaxText, d.MaxText)
	if l.Timeout <= 0 {
		l.Timeout = d.Timeout
	}
	return l
}

// Extractor reads the text of one format. It is how a reader for a format this
// package does not know, the legacy binary Office files for one, is plugged in.
//
// Extract receives untrusted bytes. It must honour l and ctx, and return a
// *NotCompared to say why a file cannot be compared. A panic is recovered.
type Extractor interface {
	// Match reports whether this extractor reads the file that starts with
	// head (up to 4096 bytes).
	Match(head []byte) bool
	// Format names the format, "doc" for instance.
	Format() string
	// Extract returns the text of the whole file.
	Extract(ctx context.Context, data []byte, l Limits) (string, error)
}

// NotCompared says that a file is a document whose content was not compared,
// and why. It is an error.
type NotCompared struct {
	Path   string
	Format string
	Reason string
}

func (n *NotCompared) Error() string {
	return fmt.Sprintf("%s: %s not compared: %s", n.Path, n.Format, n.Reason)
}

func refuse(format, reason string, args ...any) *NotCompared {
	return &NotCompared{Format: format, Reason: fmt.Sprintf(reason, args...)}
}

// ErrNotDocument is returned by Read for a file that is not a document.
var ErrNotDocument = errors.New("not a document")

const headBytes = 4096

// file is what Read needs of an open file.
type file interface {
	io.Reader
	io.ReaderAt
	io.Closer
	Stat() (fs.FileInfo, error)
}

// openFile is a variable so that a test can hand Read a file that fails.
var openFile = func(path string) (file, error) { return os.Open(path) }

// Document is what was read of one file.
type Document struct {
	// Text is what is compared. Format names the file's format; it is set, when
	// known, on an error too.
	Text, Format string
	// Unread names what the file holds that Text does not include: headers,
	// comments, images and so on. An empty list does not say that the text is
	// all there is to see: layout and drawings made of lines are never read.
	Unread []string
}

// unreadByPlugin is what Unread says of a text had from an Extractor of the
// caller's, which does not tell what it left out.
const unreadByPlugin = "whatever the plugged-in reader leaves out"

// Read returns the text of the document at path, the name of its format and
// what was left unread.
//
// The format is decided by the content, never by the name. The error is
// ErrNotDocument for any other kind of file, a *NotCompared for a document
// whose text cannot be had, and the underlying error when the file cannot be
// read.
//
// Read returns when l.Timeout or ctx ends, even if a parser which does not look
// at its context is still working: that goroutine then runs on, and holds the
// file's bytes, until the parser returns. Limits bound what it may allocate.
//
// At most 4 parsers are alive at once in the process, those given up on
// included, and Read waits for a place. When parsers nobody waits for hold all
// of them, the file is not opened and the error is a *NotCompared.
func Read(ctx context.Context, path string, l Limits, extra ...Extractor) (Document, error) {
	l = l.orDefaults()
	none := Document{}
	f, err := openFile(path)
	if err != nil {
		return none, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return none, err
	}
	head := make([]byte, headBytes)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return none, err
	}
	head = head[:n]

	var ex Extractor
	for _, e := range append(append([]Extractor{}, extra...), builtin{pdfKind}, builtin{zipKind}, builtin{oleKind}, builtin{rtfKind}) {
		if e.Match(head) {
			ex = e
			break
		}
	}
	if ex == nil {
		return none, ErrNotDocument
	}
	format := ex.Format()
	fail := func(nc *NotCompared) (Document, error) {
		nc.Path = path
		return Document{Format: nc.Format}, nc
	}
	if b, ok := ex.(builtin); ok && b.kind == zipKind {
		// Only the directory is read here, so that an archive which is not a
		// document is never loaded.
		format, err = zipFormat(f, info.Size(), head, l)
		var nc *NotCompared
		if errors.As(err, &nc) {
			return fail(nc)
		}
		if err != nil {
			return none, err
		}
	}
	if info.Size() > l.MaxFileBytes {
		return fail(refuse(format, "larger than %d bytes", l.MaxFileBytes))
	}
	// Before the file is loaded: with no parser to take it, it is not.
	place, err := parsers.acquire(ctx)
	if err != nil {
		return fail(refuse(format, "%v", err))
	}
	data, err := io.ReadAll(io.LimitReader(io.MultiReader(&sliceReader{head}, f), l.MaxFileBytes+1))
	if err != nil {
		place.release()
		return none, err
	}

	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	type result struct {
		text, format string
		unread       []string
		err          error
	}
	done := make(chan result, 1)
	// A goroutine of its own, so that a parser which does not look at ctx
	// cannot hold the scan, and so that its panic can be recovered.
	// The goroutine takes its own copy: it may still be running after Read
	// has returned and written its named results.
	go func(format string) {
		var r result
		defer func() {
			if p := recover(); p != nil {
				r = result{format: format, err: refuse(format, "the reader crashed: %v", p)}
			}
			place.release()
			done <- r
		}()
		r.format = format
		if b, ok := ex.(builtin); ok {
			u := &found{}
			r.text, r.format, r.err = b.read(ctx, data, l, format, u)
			r.unread = u.list()
		} else {
			r.text, r.err = ex.Extract(ctx, data, l)
			r.unread = []string{unreadByPlugin}
		}
	}(format)
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		place.abandon()
		r = result{format: format, err: ctx.Err()}
	}
	if r.err != nil {
		if errors.Is(r.err, ErrNotDocument) {
			return none, ErrNotDocument
		}
		var nc *NotCompared
		switch {
		case errors.As(r.err, &nc):
		case errors.Is(r.err, context.DeadlineExceeded):
			nc = refuse(r.format, "took longer than %v", l.Timeout)
		default:
			nc = refuse(r.format, "%v", r.err)
		}
		return fail(nc)
	}
	if len(r.text) > l.MaxText {
		return fail(refuse(r.format, "more than %d bytes of text", l.MaxText))
	}
	return Document{r.text, r.format, r.unread}, nil
}

type sliceReader struct{ b []byte }

func (s *sliceReader) Read(p []byte) (int, error) {
	if len(s.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.b)
	s.b = s.b[n:]
	return n, nil
}
