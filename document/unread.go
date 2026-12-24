package document

import (
	"context"
	"encoding/xml"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/go-pdfkit/reader"
)

// The parts a file may hold that its text does not include. A reader names those
// it finds, so that a match is never read as saying more than it does.
const (
	unreadHeaders     = "headers and footers"
	unreadComments    = "comments"
	unreadNotes       = "speaker notes"
	unreadImages      = "images"
	unreadCharts      = "charts"
	unreadDiagrams    = "diagrams"
	unreadEmbedded    = "embedded objects"
	unreadDrawings    = "drawings"
	unreadFormulas    = "formulas (only their stored values are read)"
	unreadAnnotations = "annotations"
	unreadForms       = "form fields"
	unreadAttachments = "attachments"
)

// found collects the names of unread parts, each once.
type found struct {
	names []string
	// uncached counts the formulas that have no stored value, of which nothing
	// at all is read.
	uncached int
}

func (f *found) add(name string) {
	if !slices.Contains(f.names, name) {
		f.names = append(f.names, name)
	}
}

func (f *found) list() []string {
	out := slices.Clone(f.names)
	slices.Sort(out)
	if f.uncached > 0 {
		out = append(out, fmt.Sprintf("%d formulas without a stored value", f.uncached))
	}
	return out
}

// entries notes what the names of a package's entries tell.
func (f *found) entries(names []string) {
	for _, n := range names {
		base := path.Base(n)
		if strings.HasSuffix(n, "/") {
			continue
		}
		xmlPart := strings.HasSuffix(base, ".xml")
		switch {
		case strings.Contains(n, "/media/") || strings.HasPrefix(n, "Pictures/"):
			f.add(unreadImages)
		case strings.Contains(n, "/charts/"):
			f.add(unreadCharts)
		case strings.Contains(n, "/diagrams/"):
			f.add(unreadDiagrams)
		case strings.Contains(n, "/embeddings/") || strings.HasPrefix(n, "Object "):
			f.add(unreadEmbedded)
		case strings.Contains(n, "/drawings/drawing"):
			f.add(unreadDrawings)
		case strings.Contains(n, "/notesSlides/"):
			f.add(unreadNotes)
		case xmlPart && (strings.HasPrefix(base, "header") || strings.HasPrefix(base, "footer")):
			f.add(unreadHeaders)
		case xmlPart && (strings.HasPrefix(base, "comment") || strings.HasPrefix(base, "threadedComment")):
			f.add(unreadComments)
		}
	}
}

// odf notes what an OpenDocument XML part holds beside its text.
func (f *found) odf(ctx context.Context, data []byte) error {
	// A cell with a formula and no value type has no stored value.
	return walkXML(ctx, data, func(tok xml.Token) error {
		// Any other token leaves the zero element, whose name matches no case.
		s, _ := tok.(xml.StartElement)
		switch s.Name.Local {
		case "header", "footer", "header-left", "footer-left", "header-first", "footer-first":
			f.add(unreadHeaders)
		case "annotation":
			f.add(unreadComments)
		case "notes":
			f.add(unreadNotes)
		case "table-cell":
			formula, value := false, false
			for _, a := range s.Attr {
				switch a.Name.Local {
				case "formula":
					formula = true
				case "value-type":
					value = true
				}
			}
			if formula {
				f.add(unreadFormulas)
				if !value {
					f.uncached++
				}
			}
		}
		return nil
	})
}

// The bounds of the search of a PDF's page resources.
const (
	maxXObjects  = 10000
	maxFormDepth = 4
)

// pdf notes the images, annotations, form fields and attachments of a PDF. What
// cannot be resolved is passed over: it says nothing either way.
func (f *found) pdf(ctx context.Context, d *reader.Document, pages int) error {
	dict := func(o reader.Object) reader.Dict {
		o, _ = d.Resolve(o)      // nil when it fails, which is no dictionary
		m, _ := reader.ToDict(o) // a stream gives its dictionary
		return m
	}
	left := maxXObjects
	var images func(resources reader.Object, depth int)
	images = func(resources reader.Object, depth int) {
		for _, o := range dict(dict(resources)["XObject"]) {
			if left--; left < 0 || slices.Contains(f.names, unreadImages) {
				// Found already, or too many to look at: say the file may hold some.
				f.add(unreadImages)
				return
			}
			x := dict(o)
			switch x["Subtype"] {
			case reader.Name("Image"):
				f.add(unreadImages)
			case reader.Name("Form"):
				if depth < maxFormDepth {
					images(x["Resources"], depth+1)
				} else {
					f.add(unreadImages) // too deep to look: it may hold some
				}
			}
		}
	}
	for i := 1; i <= pages; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		page, err := d.Page(i)
		if err != nil {
			continue
		}
		images(page["Resources"], 0)
		if a, err := d.Resolve(page["Annots"]); err == nil {
			list, _ := a.(reader.Array)
			for _, o := range list[:min(len(list), maxXObjects)] {
				switch dict(o)["Subtype"] {
				case reader.Name("Link"), reader.Name("Popup"), reader.Name("Widget"), nil:
				default:
					f.add(unreadAnnotations)
				}
			}
		}
	}
	catalog, _ := d.Catalog() // nil when there is none: every lookup finds nothing
	if a, err := d.Resolve(dict(catalog["AcroForm"])["Fields"]); err == nil {
		if fields, ok := a.(reader.Array); ok && len(fields) > 0 {
			f.add(unreadForms)
		}
	}
	if dict(catalog["Names"])["EmbeddedFiles"] != nil {
		f.add(unreadAttachments)
	}
	return nil
}
