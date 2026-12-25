package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-perceptual/dedupe/find"
)

func writeODT(t *testing.T, path, text string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, part := range [][2]string{
		{"mimetype", "application/vnd.oasis.opendocument.text"},
		{"content.xml", `<d xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><text:p>` + text + `</text:p></office:body></d>`},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: part[0], Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(part[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func text(seed, n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("w" + strconv.Itoa((i*i+seed*7919)%100003) + "x ")
	}
	return b.String()
}

func TestTheReportOnDocuments(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	writeODT(t, at("a.odt"), text(1, 600))
	writeODT(t, at("b.odt"), strings.ToUpper(text(1, 600)))
	writeODT(t, at("part.odt"), text(1, 150))
	writeODT(t, at("x.odt"), text(50, 600)+" total 100")
	writeODT(t, at("y.odt"), text(50, 600)+" total 200")
	writeODT(t, at("short.odt"), "a few words"+strings.Repeat(" ", 1200))

	out, err := runCLI(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"compared the text of 5 document(s)", "SAME EXTRACTED TEXT, NOT duplicates (only the words were compared) — 1 group(s)",
		"ONE TEXT INSIDE ANOTHER (an extract or an earlier version), NOT duplicates — 1 pair(s)", "100% of " + at("part.odt"),
		"SIMILAR TEXT, NOT duplicates — 1 pair(s)\n  resemblance 0.99\n", `differs: "total 100" / "total 200"`,
		"NOT COMPARED", at("short.odt") + ": odt: too little text",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// Nothing here has identical bytes: nothing to recover, nothing to keep.
	for _, not := range []string{"keep ", "recoverable"} {
		if strings.Contains(out, not) {
			t.Errorf("%q in\n%s", not, out)
		}
	}

	for _, name := range []string{"a.odt", "b.odt", "part.odt", "x.odt"} {
		if err := os.Remove(at(name)); err != nil {
			t.Fatal(err)
		}
	}
	out, err = runCLI(t, dir, "--only", "document")
	if err != nil || !strings.Contains(out, "no duplicates found among what was compared") {
		t.Errorf("%v\n%s", err, out)
	}
}

// What was not compared by content is said so, and a file that was not read is
// never reported as having no identical copy.
func TestTheVerdictWhenNothingWasComparedByContent(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []struct{ name, text string }{{"a.txt", "one"}, {"b.txt", "two"}} {
		if err := os.WriteFile(filepath.Join(dir, f.name), []byte(strings.Repeat(f.text, 1000)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runCLI(t, dir)
	if err != nil || !strings.Contains(out, "no identical files; nothing was compared by content") {
		t.Errorf("%v\n%s", err, out)
	}

	for _, res := range []find.Result{
		{ReadErrors: []error{errors.New("unread")}},
		{WalkErrors: []error{errors.New("unwalked")}},
	} {
		var b bytes.Buffer
		report(&b, res)
		if got := b.String(); got != "\nnothing was compared by content, and some files could not be read\n" {
			t.Errorf("%q", got)
		}
	}
}

// The library refuses these values too, but in the words of its Options. The
// command must answer in the words of the flag the user typed.
func TestTheDocumentFlagsAreValidated(t *testing.T) {
	for _, c := range []struct{ flag, value, want string }{
		{"--document-threshold", "0", "--document-threshold must be above 0 and at most 1, got 0"},
		{"--containment-threshold", "2", "--containment-threshold must be above 0 and at most 1, got 2"},
		{"--only", "text", `--only must be image, audio, video or document, got "text"`},
	} {
		_, err := runCLI(t, t.TempDir(), c.flag, c.value)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s %s: got %v, want %q", c.flag, c.value, err, c.want)
		}
	}
}
