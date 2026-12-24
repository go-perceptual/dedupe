package find

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

var errOnce = errors.New("the read failed once")

// failsOnce hands out one byte a call and fails one call, then carries on: only
// a reader that stops at the failure can report it.
type failsOnce struct {
	r     io.Reader
	after int
}

func (f *failsOnce) Read(p []byte) (int, error) {
	f.after--
	if f.after == -1 {
		return 0, errOnce
	}
	return iotest.OneByteReader(f.r).Read(p)
}

// A failed read is reported, wherever it happens. The bytes are chosen so that a
// walker reading on past the failure would find a whole file.
func TestAFailedReadIsReportedNotReadPast(t *testing.T) {
	const head = "GIF89a\x01\x00\x01\x00\x00\x00\x00"
	gifs := map[string]string{
		"global table":    "GIF89a\x01\x00\x01\x00\x80\x00\x00;;;;;;;",
		"block kind":      head + ";",
		"label":           head + "!\x01\x03\x00;x\x00;",
		"control":         head + "!\xf9\x00;",
		"sub-block size":  head + "!\xfe;" + strings.Repeat("a", ';') + "\x00;",
		"sub-block bytes": head + "!\xfe\x02\x00;\x00;",
		"descriptor":      head + ",\x00\x00;\x00\x00\x00\x00\x00\x00\x02\x00;",
	}
	for name, data := range gifs {
		if _, _, err := gifInfo(strings.NewReader(data)); err != nil {
			t.Errorf("%s: whole: %v", name, err)
		}
		for n := range strings.LastIndexByte(data, ';') + 1 {
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Errorf("%s, read %d: crashed: %v", name, n, p)
					}
				}()
				if _, _, err := gifInfo(&failsOnce{strings.NewReader(data), n}); err == nil {
					t.Errorf("%s, read %d: read past the failure", name, n)
				}
			}()
		}
	}
	// The cause is kept where the refusal alone would not tell it from a bad file.
	if _, _, err := gifInfo(&failsOnce{strings.NewReader(gifs["block kind"]), len(head)}); !errors.Is(err, errOnce) {
		t.Errorf("block kind: %v", err)
	}
	png := string(binary.BigEndian.AppendUint32(nil, 8)) + "acTL\x00\x00\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00IDAT"
	for n := 8; n < 12; n++ {
		if _, _, err := pngInfo(&failsOnce{strings.NewReader(png), n}); !errors.Is(err, errOnce) {
			t.Errorf("acTL, read %d: %v", n, err)
		}
	}
}

func TestAnUnknownGIFBlockIsRefusedBeforeTheTrailer(t *testing.T) {
	if _, _, err := gifInfo(strings.NewReader("GIF89a\x01\x00\x01\x00\x00\x00\x00\x99;")); !errors.Is(err, errBadGIF) {
		t.Errorf("unknown block: %v", err)
	}
}

// seeksBadly rewinds and says it failed.
type seeksBadly struct{ *bytes.Reader }

func (s seeksBadly) Seek(offset int64, whence int) (int64, error) {
	n, _ := s.Reader.Seek(offset, whence)
	return n, errOnce
}

func TestReadingAPictureSaysWhyItCannot(t *testing.T) {
	whole := pngBytes(t, disc(64))
	if _, err := decodeBounded(seeksBadly{bytes.NewReader(whole)}); !errors.Is(err, errOnce) {
		t.Errorf("no rewind: %v", err)
	}
	if _, err := decodeBounded(bytes.NewReader(whole[:len(whole)/2])); err == nil {
		t.Error("a cut picture was decoded")
	}
	dir := t.TempDir()
	put(t, dir, "cut.png", whole[:len(whole)/2])
	if _, _, err := inspectPixels(filepath.Join(dir, "cut.png")); err == nil {
		t.Error("a cut picture was inspected")
	}
	if _, _, err := inspectPixels(filepath.Join(dir, "absent.png")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("absent: %v", err)
	}
}

func TestAPictureThatCannotBeWalkedIsUnknownNotACrash(t *testing.T) {
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("crashed: %v", p)
		}
	}()
	if a, c := pixelsOf(struct{ image.Image }{disc(4)}); a != "" || c != "" {
		t.Errorf("no RGBA64At: %q %q", a, c)
	}
}

// A file whose walk failed says nothing of what the walk was for.
func TestAFailedWalkLeavesThePropertiesUnknown(t *testing.T) {
	var p Properties
	gifProperties(strings.NewReader("GIF89a\x01\x00\x01\x00\x00\x00\x00"), &p)
	if p.Transparency != "" || p.Frames != 0 {
		t.Errorf("a GIF cut before its first frame: %+v", p)
	}
	// An RGB PNG of which only what follows IHDR cannot be skipped: the picture
	// data a walker reading on would find is not believed.
	head := "\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02"
	p = Properties{}
	pngProperties(&failsOnce{strings.NewReader(head + "\x00\x00\x00\x00IDAT"), len(head)}, &p)
	if p.Transparency != "" || p.Frames != 0 {
		t.Errorf("a PNG cut in its header: %+v", p)
	}
}
