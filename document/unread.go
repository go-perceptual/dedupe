package document

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/go-ooxml/opc"
	"github.com/go-pdfkit/reader"
)

// The parts a file may hold that its text does not include. A reader names those
// it finds, so that a match is never read as saying more than it does. The list
// is not complete: what a format can hold that is not looked for here is left
// unsaid.
const (
	unreadHeaders     = "headers and footers"
	unreadComments    = "comments"
	unreadNotes       = "speaker notes"
	unreadImages      = "images"
	unreadMedia       = "audio and video"
	unreadCharts      = "charts"
	unreadDiagrams    = "diagrams"
	unreadEmbedded    = "embedded objects"
	unreadDrawings    = "drawings"
	unreadDeletions   = "tracked deletions"
	unreadSymbols     = "symbol characters"
	unreadFormulas    = "formulas (only their stored values are read)"
	unreadAnnotations = "annotations"
	unreadForms       = "form fields"
	unreadAttachments = "attachments"
	unreadImported    = "imported content"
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

// entries notes what the names of a package's entries tell. It looks at every
// entry, those that are not part names included.
func (f *found) entries(zr *zip.Reader) {
	for _, e := range zr.File {
		n := "/" + entryName(e.Name)
		if strings.HasSuffix(n, "/") {
			continue
		}
		base := path.Base(n)
		xmlPart := strings.HasSuffix(base, ".xml")
		switch {
		case strings.Contains(n, "/media/") || strings.Contains(n, "/pictures/"):
			f.add(unreadImages)
		case strings.Contains(n, "/charts/"):
			f.add(unreadCharts)
		case strings.Contains(n, "/diagrams/"):
			f.add(unreadDiagrams)
		case strings.Contains(n, "/embeddings/") || strings.HasPrefix(n, "/object "):
			f.add(unreadEmbedded)
		case strings.Contains(n, "/drawings/drawing"):
			f.add(unreadDrawings)
		case strings.Contains(n, "/notesslides/"):
			f.add(unreadNotes)
		case xmlPart && (strings.HasPrefix(base, "header") || strings.HasPrefix(base, "footer")):
			f.add(unreadHeaders)
		case xmlPart && (strings.HasPrefix(base, "comment") || strings.HasPrefix(base, "threadedcomment")):
			f.add(unreadComments)
		}
	}
}

// relationKinds names what the last word of a relationship type leads to.
var relationKinds = map[string]string{
	"header": unreadHeaders, "footer": unreadHeaders,
	"comments": unreadComments, "threadedComment": unreadComments,
	"notesSlide": unreadNotes,
	"image":      unreadImages,
	"audio":      unreadMedia, "video": unreadMedia, "media": unreadMedia,
	"chart": unreadCharts, "chartEx": unreadCharts,
	"diagramData": unreadDiagrams,
	"oleObject":   unreadEmbedded, "package": unreadEmbedded,
	"drawing": unreadDrawings, "vmlDrawing": unreadDrawings,
	"aFChunk": unreadImported, // what a w:altChunk brings in
}

// contentKinds names what a content type that holds a key is.
var contentKinds = []struct{ holds, name string }{
	{"image/", unreadImages},
	{"audio/", unreadMedia},
	{"video/", unreadMedia},
	{".header+xml", unreadHeaders},
	{".footer+xml", unreadHeaders},
	{".comments+xml", unreadComments},
	{".threadedcomments+xml", unreadComments},
	{".notesslide+xml", unreadNotes},
	{"drawingml.chart+xml", unreadCharts},
	{".chartex+xml", unreadCharts},
	{".diagramdata+xml", unreadDiagrams},
	{".oleobject", unreadEmbedded},
	{"officedocument.drawing+xml", unreadDrawings},
	{"officedocument.vmldrawing", unreadDrawings},
}

// declared notes what a package says it holds, whatever its parts are called:
// the content type of every part and the type of every relationship.
func (f *found) declared(ctx context.Context, pkg *opc.Package) error {
	for _, part := range pkg.Parts() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ct := strings.ToLower(pkg.ContentType(part))
		for _, k := range contentKinds {
			if strings.Contains(ct, k.holds) {
				f.add(k.name)
			}
		}
		rels, err := pkg.Rels(part)
		if err != nil {
			return err
		}
		for _, r := range rels {
			if name, ok := relationKinds[path.Base(r.Type)]; ok {
				f.add(name)
			}
		}
	}
	return nil
}

// ooxml notes what an element of a Word or PowerPoint part leaves out of the
// text.
func (f *found) ooxml(s xml.StartElement) {
	switch s.Name.Local {
	case "delText", "moveFrom":
		f.add(unreadDeletions)
	case "sym":
		if strings.Contains(s.Name.Space, "wordprocessingml") {
			f.add(unreadSymbols)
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
		case "tracked-changes":
			f.add(unreadDeletions)
		case "image":
			f.add(unreadImages)
		case "object", "object-ole":
			f.add(unreadEmbedded)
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

// inline notes an image written into a content stream itself.
func (f *found) inline(d *reader.Document, content []byte) {
	// Most streams have none, and need not be taken apart to know it.
	if !bytes.Contains(content, []byte("BI")) {
		return
	}
	s := d.ContentScanner(content)
	for op, ok := s.Next(); ok; op, ok = s.Next() {
		if op.Image != nil {
			f.add(unreadImages)
			return
		}
	}
}

// pdf notes the images, annotations, form fields and attachments of a PDF. What
// cannot be resolved is passed over: it says nothing either way.
func (f *found) pdf(ctx context.Context, d *reader.Document, pages int) error {
	dict := func(o reader.Object) reader.Dict {
		o, _ = d.Resolve(o)      // nil when it fails, which is no dictionary
		m, _ := reader.ToDict(o) // a stream gives its dictionary
		return m
	}
	left := maxXObjects
	seen := map[*reader.Stream]bool{}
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
				r, _ := d.Resolve(o)
				if form, ok := r.(*reader.Stream); ok && !seen[form] {
					seen[form] = true
					f.inline(d, d.DecodeStreamRecovering(form).Data)
				}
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
		if !slices.Contains(f.names, unreadImages) {
			content, _ := d.PageContent(i) // what cannot be decoded shows nothing
			f.inline(d, content)
		}
		if a, err := d.Resolve(page["Annots"]); err == nil {
			list, _ := a.(reader.Array)
			for _, o := range list[:min(len(list), maxXObjects)] {
				switch dict(o)["Subtype"] {
				case reader.Name("Link"), reader.Name("Popup"), nil:
				case reader.Name("Widget"):
					f.add(unreadForms) // whether or not the catalog lists it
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
