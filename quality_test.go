package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-perceptual/dedupe/find"
)

func TestTheReportSaysWhyTheFirstFileIsKept(t *testing.T) {
	out, err := runCLI(t, tree(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"why keep: identical bytes; first path in order",
		"why keep: lossless png vs lossy jpeg",
		"note: a lossless file made from a lossy one is not detected",
		"keeping the first of each group",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestJSONCarriesThePropertiesAndTheReason(t *testing.T) {
	out, err := runCLI(t, "--json", tree(t))
	if err != nil {
		t.Fatal(err)
	}
	var got jsonReport
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v in:\n%s", err, out)
	}
	if got.Walked != 4 || got.Incomplete || len(got.Groups) != 2 {
		t.Fatalf("%+v", got)
	}
	exact, near := got.Groups[0], got.Groups[1]
	if exact.Kind != "exact" || exact.Reason.Code != find.ReasonIdentical || exact.Files[0].Properties != nil {
		t.Errorf("exact: %+v", exact)
	}
	if near.Kind != "near" || near.Reason.Code != find.ReasonCompression || !near.Files[0].Keep || near.Files[1].Keep {
		t.Errorf("near: %+v", near)
	}
	if p := near.Files[1].Properties; p == nil || p.Width != 200 || p.JPEGQuality != 85 || p.Compression != "lossy" {
		t.Errorf("properties: %+v", p)
	}
}

// An empty tree still answers in JSON, with an empty list rather than null, and
// a path that could not be read is in the document.
func TestJSONWithNothingToReport(t *testing.T) {
	out, err := runCLI(t, "--json", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"groups": []`) || !strings.Contains(out, `"incomplete": false`) {
		t.Errorf("%s", out)
	}

	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("this system reads a mode 000 directory")
	}
	out, err = runCLI(t, "--json", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"incomplete": true`) || !strings.Contains(out, "locked") {
		t.Errorf("%s", out)
	}
}
