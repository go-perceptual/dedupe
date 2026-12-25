package main

import (
	"encoding/json"
	"image"
	"image/color"
	"path/filepath"
	"strings"
	"testing"
)

// A decided group marks its first file, and only that one, as the one to keep.
func TestADecidedGroupMarksOnlyTheFirstFile(t *testing.T) {
	base := picture(200, 150, 1)
	dir := t.TempDir()
	writeJPEG(t, filepath.Join(dir, "a.jpg"), base, 85)
	writePNG(t, filepath.Join(dir, "b.png"), base)

	text, err := runCLI(t, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	for mark, name := range map[string]string{"    keep  ": "b.png", "      dup ": "a.jpg"} {
		if want := mark + filepath.Join(dir, name); !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if n := strings.Count(text, "keep  "); n != 1 {
		t.Errorf("%d files marked keep:\n%s", n, text)
	}
}

// A colour JPEG and its grey lossless PNG: the text report marks no file to keep,
// and the JSON one says undecided with every keep false.
func TestAnUndecidedGroupProposesNoFile(t *testing.T) {
	base := picture(200, 150, 1)
	b := base.Bounds()
	tinted, grey := image.NewRGBA(b), image.NewGray(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			v := color.GrayModel.Convert(base.At(x, y)).(color.Gray).Y
			c := color.RGBA{v, v / 2, v / 3, 255}
			tinted.SetRGBA(x, y, c)
			grey.Set(x, y, c)
		}
	}
	dir := t.TempDir()
	writeJPEG(t, filepath.Join(dir, "a.jpg"), tinted, 85)
	writePNG(t, filepath.Join(dir, "b.png"), grey)

	text, err := runCLI(t, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	for _, want := range []string{"  ?  ", "why nothing is kept: ", "a.jpg has the better colour (color vs gray)",
		"b.png is better on compression (lossless png vs lossy jpeg)",
		"0 B recoverable in total, from the decided groups, keeping the file marked keep", "1 group(s) undecided"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	for _, never := range []string{"keep  ", "  dup ", "why keep:"} {
		if strings.Contains(text, never) {
			t.Errorf("text has %q:\n%s", never, text)
		}
	}

	out, err := runCLI(t, "--json", dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var report struct {
		Groups []struct {
			Undecided   bool
			Recoverable int64
			Reason      struct{ Code string }
			Files       []struct{ Keep *bool }
		}
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Groups) != 1 {
		t.Fatalf("groups: %s", out)
	}
	g := report.Groups[0]
	if !g.Undecided || g.Reason.Code != "undecided" || g.Recoverable != 0 || len(g.Files) != 2 {
		t.Errorf("group: %s", out)
	}
	for _, f := range g.Files {
		if f.Keep == nil || *f.Keep {
			t.Errorf("keep: %s", out)
		}
	}
}
