package find

import (
	"bytes"
	"slices"
	"testing"
)

func imageCriterion(t *testing.T, name string) criterion {
	t.Helper()
	for _, c := range imageCriteria(nil) {
		if c.name == name {
			return c
		}
	}
	t.Fatalf("no %q criterion", name)
	return criterion{}
}

func TestACriterionKnowsNothingAboutAFileThatCouldNotBeRead(t *testing.T) {
	c := imageCriterion(t, "frame count")
	// A crash is turned into a failure, each call on its own.
	survive := func(name string, call func()) {
		defer func() {
			if p := recover(); p != nil {
				t.Errorf("%s: panic: %v", name, p)
			}
		}()
		call()
	}
	survive("read(nil)", func() {
		if v, ok := c.read(nil); v != 0 || ok {
			t.Errorf("read(nil) = %v, %v, want 0, false", v, ok)
		}
	})
	survive("shownBy(nil)", func() {
		if c.shownBy(nil) {
			t.Error("shownBy(nil) = true")
		}
	})
	known := File{Properties: &Properties{Frames: 2}}
	if !knownForAll([]File{known, known}, c) {
		t.Error("knownForAll = false for two counted files")
	}
	if knownForAll([]File{known, {}}, c) {
		t.Error("knownForAll = true with an unread file")
	}
}

// One frame is a count, not an animation; a damaged file's three are one, though
// they rank nothing.
func TestOneFrameIsNotShownAsAFrameCount(t *testing.T) {
	c := imageCriterion(t, "frame count")
	for _, s := range []struct {
		p    Properties
		want bool
	}{
		{Properties{Frames: 1}, false},
		{Properties{Frames: 2}, true},
		{Properties{Frames: 3, framesAtLeast: true}, true},
	} {
		if got := c.shownBy(&s.p); got != s.want {
			t.Errorf("%d frames, at least %v: shownBy = %v", s.p.Frames, s.p.framesAtLeast, got)
		}
	}
}

func TestADamagedFilesFrameCountIsSaidToBeAMinimum(t *testing.T) {
	whole := &Properties{Width: 320, Height: 100, Frames: 2}
	cut := &Properties{Width: 200, Height: 100, Frames: 5, framesAtLeast: true}
	wantUndecided(t, ranked("near", nil, whole, cut), "at least 5 frames vs 2")
}

func TestAFileIsNamedByItsPathOnlyWhenItsNameIsShared(t *testing.T) {
	files := []File{{Path: "/x/a.png"}, {Path: "/y/a.png"}, {Path: "/y/b.png"}}
	for i, want := range []string{"/x/a.png", "/y/a.png", "b.png"} {
		if got := nameOf(files, i); got != want {
			t.Errorf("nameOf(%d) = %q, want %q", i, got, want)
		}
	}
}

func TestPNGFrameCountStopsAtWhatItCannotRead(t *testing.T) {
	control := pngChunk("fcTL", make([]byte, 26))
	data := pngChunk("fdAT", make([]byte, 8))
	frame := slices.Concat(control, data)

	// Only whole chunks of data count.
	cut := slices.Concat(frame, control, data[:len(data)-6])
	if n, all := pngFrameCount(bytes.NewReader(cut)); n != 1 || !all {
		t.Errorf("cut data chunk: %d, %v, want 1, true", n, all)
	}
	// Nothing is taken from after a failed read.
	// What follows the error would be read as a second frame by a walk that went
	// on, four bytes further.
	after := slices.Concat(make([]byte, 4), frame)
	if n, all := pngFrameCount(&flaky{chunks: [][]byte{slices.Clone(frame), after}}); n != 1 || !all {
		t.Errorf("failed read: %d, %v, want 1, true", n, all)
	}
	// A length no PNG may declare is refused without reading on.
	huge := bytes.NewReader(slices.Concat(frame, []byte{0xff, 0xff, 0xff, 0xf0}, []byte("fdAT"), make([]byte, 1<<16)))
	if n, all := pngFrameCount(huge); n != 1 || !all {
		t.Errorf("huge length: %d, %v, want 1, true", n, all)
	}
	if huge.Len() == 0 {
		t.Error("huge length: the rest of the file was read")
	}
}
