package document

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var sample = prose(5, 400)

func words(text string) []string { return Tokens(text) }

// readText is Read, taken apart.
func readText(ctx context.Context, path string, l Limits, extra ...Extractor) (string, string, error) {
	d, err := Read(ctx, path, l, extra...)
	return d.Text, d.Format, err
}

// Every format must give the words of the one text, in order.
func TestEveryFormatReadsTheSameWords(t *testing.T) {
	want := words(strings.Join(sample, "\n"))
	foot := append(slices.Clone(want), "footnoteword")
	for _, c := range []struct {
		format string
		data   []byte
		want   []string
	}{
		{"docx", docx(t, sample), foot},
		{"pdf", pdf(t, sample, 90, ""), want},
		{"pptx", pptx(t, [][]string{sample[:10], sample[10:]}), want},
		{"xlsx", xlsx(t, sample), want},
		{"odt", odf(t, "text", sample), want},
		{"ods", odf(t, "spreadsheet", sample), want},
		{"odp", odf(t, "presentation-template", sample), want},
	} {
		// The name says nothing: the content decides.
		text, format, err := readText(context.Background(), write(t, "x.bin", c.data), Limits{})
		if err != nil || format != c.format {
			t.Errorf("%s: format %q, %v", c.format, format, err)
			continue
		}
		if got := words(text); !slices.Equal(got, c.want) {
			i := 0
			for i < min(len(got), len(c.want)) && got[i] == c.want[i] {
				i++
			}
			t.Errorf("%s: %d words, want %d; first difference at %d: %v / %v", c.format, len(got), len(c.want), i,
				got[i:min(i+4, len(got))], c.want[i:min(i+4, len(c.want))])
		}
	}
}

func TestAFileThatCannotBeComparedSaysWhy(t *testing.T) {
	ole := func(body string) []byte {
		return append([]byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"), body...)
	}
	for name, c := range map[string]struct {
		data   []byte
		reason string
	}{
		"legacy":            {ole("whatever"), "exact duplicates only"},
		"protected office":  {ole(string(encryptedPackage)), "password required"},
		"protected pdf":     {pdf(t, sample, 90, "secret"), "password required"},
		"protected odf":     {odf(t, "text", sample, "META-INF/manifest.xml", "<manifest:encryption-data/>"), "password required"},
		"rtf":               {[]byte(`{\rtf1 hello}`), "unsupported"},
		"odg":               {odf(t, "graphics", sample), "unsupported"},
		"epub":              {zipOf(t, "mimetype", "application/epub+zip"), "unsupported"},
		"other ooxml":       {pkg(t, "v/d.xml", "drawing.main+xml", "<a/>", nil), "unsupported"},
		"damaged pdf":       {[]byte("%PDF-1.7\nnothing else"), ""},
		"truncated docx":    {docx(t, sample)[:200], "damaged"},
		"odf no content":    {zipOf(t, "mimetype", odfPrefix+"text"), "no content.xml"},
		"broken xml":        {zipOf(t, "mimetype", odfPrefix+"text", "content.xml", "<a><b></a>"), "XML"},
		"nested too deeply": {zipOf(t, "mimetype", odfPrefix+"text", "content.xml", strings.Repeat("<a>", 300)), "deeply"},
	} {
		_, _, err := readText(context.Background(), write(t, "f", c.data), Limits{})
		var nc *NotCompared
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, c.reason) || nc.Path == "" || nc.Format == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnythingElseIsNotADocument(t *testing.T) {
	plain := zipOf(t, "a.txt", "hello")
	for name, data := range map[string][]byte{
		"empty": nil, "text": []byte("just text"), "zip": plain, "broken zip": plain[:20],
		"big zip": zipOf(t, "a", "", "b", "", "c", ""),
	} {
		_, _, err := readText(context.Background(), write(t, "f", data), Limits{MaxParts: 2})
		if !errors.Is(err, ErrNotDocument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := readText(context.Background(), t.TempDir()+"/absent", Limits{}); err == nil {
		t.Error("a missing file was read")
	}
	if _, _, err := readText(context.Background(), t.TempDir(), Limits{}); err == nil || errors.Is(err, ErrNotDocument) {
		t.Errorf("a directory: %v", err)
	}
}

// A small file that expands enormously must be REFUSED, in every container.
func TestABombIsRefused(t *testing.T) {
	big := strings.Repeat("a ", 2<<20) // 4 MiB that compresses to a few KiB
	lim := Limits{MaxPartBytes: 1 << 20, MaxExpandedBytes: 2 << 20}
	bomb := map[string][]byte{
		"docx":         docx(t, []string{big}),
		"odt":          odf(t, "text", []string{strings.Repeat("a", 4<<20)}),
		"odt manifest": odf(t, "text", sample, "META-INF/manifest.xml", big),
		"mimetype":     zipOf(t, "mimetype", big, "[Content_Types].xml", "<x/>"),
		"xlsx strings": xlsx(t, []string{strings.Repeat("a", 4<<20)}),
		"pdf stream":   flatePDF(t, big),
	}
	for name, data := range bomb {
		if len(data) > 1<<20 && name != "mimetype" {
			t.Fatalf("%s: the fixture is not compressed (%d bytes)", name, len(data))
		}
		start := time.Now()
		text, _, err := readText(context.Background(), write(t, "f", data), lim)
		var nc *NotCompared
		if !errors.As(err, &nc) || text != "" {
			t.Errorf("%s: not refused: %d bytes of text, %v", name, len(text), err)
		}
		if d := time.Since(start); d > 20*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
	}
}

// One shared string referred to many times is the amplification no
// decompression limit sees.
func TestRepeatedReferencesAreBounded(t *testing.T) {
	cells := strings.Repeat(`<c t="s"><v>0</v></c>`, 1000)
	data := pkg(t, "xl/workbook.xml", "spreadsheetml.sheet.main+xml", `<workbook/>`,
		[]string{"worksheet s.xml", "sharedStrings t.xml"},
		"xl/s.xml", "<worksheet>"+cells+"</worksheet>",
		"xl/t.xml", "<sst><si><t>"+strings.Repeat("x", 10000)+"</t></si></sst>")
	path := write(t, "f", data)
	for _, lim := range []Limits{{MaxText: 1 << 20}, {MaxCells: 10}} {
		_, _, err := readText(context.Background(), path, lim)
		var nc *NotCompared
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "limit") {
			t.Errorf("%+v: %v", lim, err)
		}
	}
}

func TestTheOtherLimits(t *testing.T) {
	for name, c := range map[string]struct {
		data []byte
		lim  Limits
		want string
	}{
		"file":  {docx(t, sample), Limits{MaxFileBytes: 100}, "larger than"},
		"pages": {pdf(t, append(slices.Clone(sample), sample...), 30, ""), Limits{MaxPages: 1}, "pages"},
		"parts": {docx(t, sample), Limits{MaxParts: 2}, "parts"},
		"text":  {pdf(t, sample, 90, ""), Limits{MaxText: 100}, "limit"},
	} {
		_, _, err := readText(context.Background(), write(t, "f", c.data), c.lim)
		var nc *NotCompared
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// stuck is a reader that only returns once its context is over. A tiny timeout
// on a real reader is not a test: a coarse timer lets the reader finish first.
type stuck struct{ plugin }

func (stuck) Extract(ctx context.Context, _ []byte, _ Limits) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestTheTimeLimit(t *testing.T) {
	path := write(t, "f", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"))
	_, _, err := readText(context.Background(), path, Limits{Timeout: time.Millisecond}, stuck{})
	var nc *NotCompared
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "longer than") {
		t.Errorf("%v", err)
	}
}

type plugin struct {
	text  string
	err   error
	panic bool
}

func (plugin) Match(head []byte) bool { return bytes.HasPrefix(head, []byte("\xd0\xcf")) }
func (plugin) Format() string         { return "doc" }
func (p plugin) Extract(context.Context, []byte, Limits) (string, error) {
	if p.panic {
		panic("boom")
	}
	return p.text, p.err
}

// A reader for another format plugs in, is preferred to the built-in refusal,
// and its crash stays inside its own file.
func TestAnExtractorPlugsIn(t *testing.T) {
	path := write(t, "f", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"))
	text, format, err := readText(context.Background(), path, Limits{}, plugin{text: "hello"})
	if text != "hello" || format != "doc" || err != nil {
		t.Errorf("%q %q %v", text, format, err)
	}
	for _, p := range []plugin{{panic: true}, {err: errors.New("no")}, {text: "too long"}} {
		_, _, err := readText(context.Background(), path, Limits{MaxText: 3}, p)
		var nc *NotCompared
		if !errors.As(err, &nc) || nc.Error() == "" {
			t.Errorf("%+v: %v", p, err)
		}
	}
	// The built-in formats satisfy the same interface.
	if _, err := (builtin{rtfKind}).Extract(context.Background(), nil, DefaultLimits()); err == nil {
		t.Error("rtf was read")
	}
}

func TestHyphensBrokenAtALineEndAreJoined(t *testing.T) {
	got := joinHyphens("the exam-\nple and the 2-\n3 range -\nnext Anti-\nEuropean")
	want := "the example and the 2-\n3 range -\nnext Anti-\nEuropean\n"
	if got != want {
		t.Errorf("%q", got)
	}
}

func TestTokens(t *testing.T) {
	got := Tokens("The ﬁnal Total: 1,234.50 EUR (co\u00adoperate) STRASSE straße end.")
	want := []string{"the", "final", "total", "1,234.50", "eur", "cooperate", "strasse", "strasse", "end"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// readEntry refuses an entry it cannot open.
func TestAnEntryThatCannotBeOpened(t *testing.T) {
	data := zipOf(t, "a", "b")
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	zr.File[0].Method = 99
	if _, err := readEntry(zr.File[0], 10); err == nil {
		t.Error("read")
	}
}

func FuzzTokens(f *testing.F) {
	f.Add("The same words, again and again: 1 2 3.")
	f.Fuzz(func(t *testing.T, text string) {
		for _, word := range Tokens(text) {
			if word == "" {
				t.Fatal("an empty word")
			}
		}
		Analyze(text)
	})
}

func FuzzRead(f *testing.F) {
	short := prose(1, 40)
	f.Add(docx(f, short))
	f.Add(xlsx(f, short))
	f.Add(pptx(f, [][]string{short}))
	f.Add(odf(f, "text", short))
	f.Add(pdf(f, short, 60, ""))
	f.Fuzz(func(t *testing.T, data []byte) {
		lim := Limits{MaxFileBytes: 1 << 20, MaxPartBytes: 1 << 20, MaxExpandedBytes: 2 << 20, MaxParts: 64,
			MaxPages: 8, MaxCells: 1000, MaxText: 1 << 16, Timeout: 5 * time.Second}
		text, _, err := readText(context.Background(), write(t, "f", data), lim)
		var nc *NotCompared
		if errors.As(err, &nc) && strings.Contains(nc.Reason, "crashed") {
			t.Errorf("a reader crashed: %s", nc.Reason)
		}
		if len(text) > lim.MaxText {
			t.Errorf("%d bytes of text", len(text))
		}
		Analyze(text)
	})
}
