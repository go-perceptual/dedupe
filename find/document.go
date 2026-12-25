package find

import (
	"context"
	"errors"
	"runtime"
	"sync"

	"github.com/go-perceptual/dedupe/document"
)

// KindDocument selects the document pass: PDF, Word, Excel, PowerPoint and
// OpenDocument files compared by their text.
const KindDocument Kind = "document"

// DocumentPair is two documents whose texts are alike. They are NOT duplicates:
// only their text was compared.
type DocumentPair struct {
	// A and B are the two files. In Result.Contained, A is the part and B the
	// whole.
	A, B File
	// Resemblance is the Jaccard index of the two shingle sets; Containment
	// the share of A found in B.
	Resemblance, Containment float64
	// Changes are the words that differ, a bounded number of them; MoreChanges
	// is how many further places differ.
	Changes     []document.Change
	MoreChanges int
	// UnreadA and UnreadB name what each file holds that was not compared.
	UnreadA, UnreadB []string
}

// DocumentGroup is documents whose texts have the same words. They are NOT
// duplicates: only their text was compared.
type DocumentGroup struct {
	Files []File
	// Unread[i] names what Files[i] holds that was not compared.
	Unread [][]string
}

// documentWorkers bounds the documents read at once: each may hold its file
// and its expanded content in memory, up to the limits of document.Limits.
const documentWorkers = 4

type readDocument struct {
	print    document.Fingerprint
	unread   []string
	compared bool
	refused  *document.NotCompared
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
	var unread [][]string
	documents := 0
	for i, r := range out {
		switch {
		case r.err != nil:
			res.ReadErrors = append(res.ReadErrors, r.err)
		case r.refused != nil:
			documents++
			res.NotCompared = append(res.NotCompared, *r.refused)
		case r.compared:
			documents++
			prints = append(prints, r.print)
			compared = append(compared, candidates[i])
			unread = append(unread, r.unread)
		}
	}
	if documents == 0 {
		return
	}
	res.Hashed[KindDocument] = len(prints)

	// The only error is ctx's, which comes with no matches and which Find
	// returns.
	m, _ := document.Compare(ctx, prints, document.Thresholds{Resemblance: o.DocumentResemblance, Containment: o.DocumentContainment})
	for _, members := range m.SameText {
		var g DocumentGroup
		for _, i := range members {
			g.Files = append(g.Files, compared[i])
			g.Unread = append(g.Unread, unread[i])
		}
		res.SameText = append(res.SameText, g)
	}
	pairs := func(in []document.Pair) (out []DocumentPair) {
		for _, p := range in {
			out = append(out, DocumentPair{
				A: compared[p.A], B: compared[p.B],
				Resemblance: p.Resemblance, Containment: p.Containment,
				Changes: p.Changes, MoreChanges: p.More,
				UnreadA: unread[p.A], UnreadB: unread[p.B],
			})
		}
		return
	}
	res.Similar, res.Contained = pairs(m.Similar), pairs(m.Contained)
	res.SimilarOmitted, res.ContainedOmitted = m.SimilarOmitted, m.ContainedOmitted
}

// fingerprint reads one file. The zero value is a file that is not a document.
func fingerprint(ctx context.Context, path string, o Options) readDocument {
	var extra []document.Extractor
	if o.Extractors != nil {
		extra = *o.Extractors
	}
	doc, err := document.Read(ctx, path, o.DocumentLimits, extra...)
	var refused *document.NotCompared
	switch {
	case errors.Is(err, document.ErrNotDocument):
		return readDocument{}
	case errors.As(err, &refused):
		return readDocument{refused: refused}
	case err != nil:
		return readDocument{err: err}
	}
	if print, ok := document.Analyze(doc.Text); ok {
		return readDocument{print: print, unread: doc.Unread, compared: true}
	}
	reason := "too little text to compare"
	if len(document.Tokens(doc.Text)) == 0 {
		reason = "no text (a scanned or image-only document?)"
	}
	return readDocument{refused: &document.NotCompared{Path: path, Format: doc.Format, Reason: reason}}
}
