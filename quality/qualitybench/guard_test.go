package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The two tests that bound a loop come first: with -failfast an endless loop
// is then reported by them, not by a test that would hang on it.

func TestRefusalEndsAtTheRoot(t *testing.T) {
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- refuseInsideGit(dir) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("a directory outside any repository is refused:", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the search for a repository does not end")
	}

	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := refuseInsideGit(filepath.Join(repo, "a", "b"))
	if err == nil || !strings.Contains(err.Error(), "inside the repository "+repo+":") {
		t.Fatal("deep inside a repository:", err)
	}
}

func TestBusyServiceIsGivenUp(t *testing.T) {
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	old := backoff
	backoff = 0
	defer func() { backoff = old }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := get(ctx, server.URL)
	if err == nil || !strings.Contains(err.Error(), "429") || asked.Load() != 7 {
		t.Fatalf("after %d requests: %v", asked.Load(), err)
	}

	backoff = time.Hour
	short, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	if _, err := get(short, server.URL); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a wait that is cancelled:", err)
	}
}

// noPanic turns a panic into a failure that says which call did it.
func noPanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatal("panic instead of an error: ", r)
		}
	}()
	f()
}

func TestGetFails(t *testing.T) {
	short := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("cut"))
	}))
	defer short.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for _, u := range []string{"http://%zz", closed.URL} {
		noPanic(t, func() {
			if _, err := get(context.Background(), u); err == nil {
				t.Error("no error for", u)
			}
		})
	}
	if b, err := get(context.Background(), short.URL); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a cut answer gives %q, %v", b, err)
	}
}

func TestFetchStops(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	old := commonsAPI
	commonsAPI = server.URL
	defer func() { commonsAPI = old }()
	fetch := func(dir string) error { return fetchCorpus(context.Background(), dir, 1, io.Discard) }

	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	photos := filepath.Join(repo, "photos")
	if err := fetch(photos); err == nil || !strings.Contains(err.Error(), "inside the repository") {
		t.Error("in a repository:", err)
	}
	if _, err := os.Stat(photos); !errors.Is(err, fs.ErrNotExist) {
		t.Error("something was made inside the repository:", err)
	}

	blocked := t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked, "tune"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fetch(blocked); err == nil {
		t.Error("a set that cannot be made is accepted")
	}

	status = http.StatusNotFound
	if err := fetch(t.TempDir()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Error("a missing service:", err)
	}
}

func TestManifestThatCannotBeWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := writeJSON(path, make(chan int)); err == nil {
		t.Error("a channel was written")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a file was left behind:", err)
	}
}

// hugeHeader is the start of a PNG that declares 10000 by 10000 pixels.
func hugeHeader() []byte {
	chunk := []byte("IHDR")
	chunk = binary.BigEndian.AppendUint32(chunk, 10000)
	chunk = binary.BigEndian.AppendUint32(chunk, 10000)
	chunk = append(chunk, 8, 2, 0, 0, 0)
	b := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), 13)
	b = append(b, chunk...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(chunk))
}

func TestKeepRefuses(t *testing.T) {
	var whole bytes.Buffer
	if err := png.Encode(&whole, textured(2*originalSide, 200, 5)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "kept.png")
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"no picture", []byte("not a picture"), "reading the header"},
		{"huge", hugeHeader(), "too large to decode"},
		{"cut", whole.Bytes()[:whole.Len()/2], "decoding the pixels"},
	} {
		noPanic(t, func() {
			if _, _, _, err := keep(c.data, out); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", c.name, err)
			}
		})
	}
	if _, _, _, err := keep([]byte("not a picture"), out); !errors.Is(err, image.ErrFormat) {
		t.Error("the cause is lost:", err)
	}
	if _, _, _, err := keep(whole.Bytes(), filepath.Join(dir, "none", "kept.png")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("into a missing directory:", err)
	}
	if runtime.GOOS == "linux" { // a device with no room left
		if _, _, _, err := keep(whole.Bytes(), "/dev/full"); err == nil {
			t.Error("a full disk is not reported")
		}
	}
}

func TestRefusalWithoutWorkingDirectory(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Skip("the working directory cannot be removed here:", err)
	}
	if _, err := filepath.Abs("x"); err == nil {
		t.Skip("this system still names a removed working directory")
	}
	if err := refuseInsideGit("x"); err == nil {
		t.Error("a directory that cannot be located is accepted")
	}
}

func TestBenchRefuses(t *testing.T) {
	if got := lanczos.At(0); got != 1 {
		t.Error("the kernel at zero is", got)
	}
	if err := runBench("[", "tune", false, io.Discard); !errors.Is(err, filepath.ErrBadPattern) {
		t.Error("a bad pattern:", err)
	}
	set := func() (dir, picture string) {
		dir = t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "tune"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir, filepath.Join(dir, "tune", "000.png")
	}

	dir, picture := set()
	if err := os.Symlink(filepath.Join(dir, "nothing"), picture); err != nil {
		t.Fatal(err)
	}
	if err := runBench(dir, "tune", false, io.Discard); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a picture that cannot be opened:", err)
	}

	dir, picture = set()
	if err := os.WriteFile(picture, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	noPanic(t, func() {
		var format png.FormatError
		if err := runBench(dir, "tune", false, io.Discard); !errors.As(err, &format) {
			t.Error("a picture that is none:", err)
		}
	})
}
