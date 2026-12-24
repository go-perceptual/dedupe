package find

import (
	"context"
	"errors"
	"runtime"
	"sort"
	"sync"

	"github.com/go-perceptual/dedupe/document"
)

// KindDocument selects the document pass: PDF, Word, Excel, PowerPoint and
// OpenDocument files compared by their text.
const KindDocument Kind = "document"

// DocumentPair is two documents that are related but are not duplicates.
type DocumentPair struct {
	// A and B are the two files. In Result.Contained, A is the part and B the
	// whole.
	A, B File
	// Resemblance is the Jaccard index of the two shingle sets; Containment
	// the share of A found in B.
	Resemblance, Containment float64
}

// documentWorkers bounds the documents read at once: each may hold its file
// and its expanded content in memory, up to the limits of document.Limits.
const documentWorkers = 4

type readDocument struct {
	print    document.Fingerprint
	compared bool
	unread   *document.NotCompared
	err      error
}

// documentPass compares the text of the documents among files. Files whose
// bytes are a claimed copy of another are left out, like in the other passes.
func documentPass(ctx context.Context, files []File, o Options, claimed map[string]bool, res *Result) {
	var candidates []File
	for _, f := range files {
		if !claimed[f.Path] {
			candidates = append(candidates, f)
		}
	}
	workers := o.Workers
	if workers < 1 {
		workers = runtime.NumCPU()
	}
	workers = min(workers, documentWorkers)

	out := make([]readDocument, len(candidates))
	in := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range in {
				out[i] = fingerprint(ctx, candidates[i].Path, o)
			}
		}()
	}
	for i := range candidates {
		if ctx.Err() != nil {
			break
		}
		in <- i
	}
	close(in)
	wg.Wait()

	var prints []document.Fingerprint
	var compared []File
	documents := 0
	for i, r := range out {
		switch {
		case r.err != nil:
			res.ReadErrors = append(res.ReadErrors, r.err)
		case r.unread != nil:
			documents++
			res.NotCompared = append(res.NotCompared, *r.unread)
		case r.compared:
			documents++
			prints = append(prints, r.print)
			compared = append(compared, candidates[i])
		}
	}
	if documents == 0 {
		return
	}
	res.Hashed[KindDocument] = len(prints)

	m := document.Compare(prints, document.Thresholds{Resemblance: o.DocumentResemblance, Containment: o.DocumentContainment})
	for _, c := range m.Duplicates {
		g := Group{Kind: "document", Score: c.Score}
		for _, i := range c.Members {
			g.Files = append(g.Files, compared[i])
		}
		sortGroup(&g)
		res.Documents = append(res.Documents, g)
	}
	sort.SliceStable(res.Documents, func(i, j int) bool {
		return res.Documents[i].Recoverable() > res.Documents[j].Recoverable()
	})
	pairs := func(in []document.Pair) (out []DocumentPair) {
		for _, p := range in {
			out = append(out, DocumentPair{compared[p.A], compared[p.B], p.Resemblance, p.Containment})
		}
		return
	}
	res.Contained, res.Differing = pairs(m.Contained), pairs(m.Differing)
}

// fingerprint reads one file. The zero value is a file that is not a document.
func fingerprint(ctx context.Context, path string, o Options) readDocument {
	var extra []document.Extractor
	if o.Extractors != nil {
		extra = *o.Extractors
	}
	text, format, err := document.Read(ctx, path, o.DocumentLimits, extra...)
	var unread *document.NotCompared
	switch {
	case errors.Is(err, document.ErrNotDocument):
		return readDocument{}
	case errors.As(err, &unread):
		return readDocument{unread: unread}
	case err != nil:
		return readDocument{err: err}
	}
	if print, ok := document.Analyze(text); ok {
		return readDocument{print: print, compared: true}
	}
	reason := "too little text to compare"
	if len(document.Tokens(text)) == 0 {
		reason = "no text (a scanned or image-only document?)"
	}
	return readDocument{unread: &document.NotCompared{Path: path, Format: format, Reason: reason}}
}
