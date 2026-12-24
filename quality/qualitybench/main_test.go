package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// textured makes a grey picture with structure at several scales.
func textured(w, h int, seed uint64) *image.Gray {
	r := rand.New(rand.NewPCG(seed, 3))
	v := make([]int, w*h)
	for _, o := range [][2]int{{32, 50}, {8, 30}, {2, 20}} {
		g := make([]int, (w/o[0]+1)*(h/o[0]+1))
		for i := range g {
			g[i] = r.IntN(2*o[1]+1) - o[1]
		}
		for y := range h {
			for x := range w {
				v[y*w+x] += g[(y/o[0])*(w/o[0]+1)+x/o[0]]
			}
		}
	}
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i, x := range v {
		img.SetGray(i%w, i/w, color.Gray{uint8(min(max(128+x, 0), 255))})
	}
	return img
}

func execute(args ...string) (string, error) {
	var out bytes.Buffer
	root := RootCmd()
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tune"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The second picture is flat, and counts as an original unfit to judge.
	for i, img := range []image.Image{textured(384, 384, 1), image.NewGray(image.Rect(0, 0, 384, 384))} {
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "tune", fmt.Sprintf("%03d.png", i)), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := execute("run", "--dir", dir, "--detail")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"set tune, 2 originals", "| all |", "| noise added: no winner |", "untouched originals: 2; unfit 1,", "000.png jpeg 90 over 60 ["} {
		if !strings.Contains(out, s) {
			t.Errorf("%q is not in the output:\n%s", s, out)
		}
	}
	if _, err := execute("run", "--dir", dir, "--set", "held"); err == nil {
		t.Error("an empty set is accepted")
	}
}

func TestTally(t *testing.T) {
	for _, c := range []struct {
		truth   kind
		swapped bool
		best    int
		want    tally
	}{
		{firstBetter, false, 0, tally{right: 1}},
		{firstBetter, true, 1, tally{right: 1}},
		{firstBetter, false, 1, tally{wrong: 1}},
		{firstBetter, true, -1, tally{unsure: 1}},
		{noWinner, false, -1, tally{right: 1}},
		{noWinner, true, 0, tally{wrong: 1}},
	} {
		var got tally
		got.add(c.truth, c.swapped, c.best)
		if got != c.want {
			t.Errorf("%+v: %+v", c, got)
		}
	}
}

func TestDeclared(t *testing.T) {
	o := textured(64, 64, 2)
	for _, c := range []struct {
		name string
		a, b file
		best int
	}{
		{"finer tables", asJPEG(o, 90), asJPEG(o, 50), 0},
		{"lossless", asJPEG(o, 90), asPNG(o), 1},
		{"equal", asPNG(o), asPNG(o), -1},
		{"colour", asPNG(o), asPNG(toRGBA(o)), 1},
	} {
		if got := (declared{}).score(c.a, c.b).best; got != c.best {
			t.Errorf("%s: %d, want %d", c.name, got, c.best)
		}
	}
}

func TestFetch(t *testing.T) {
	var pictured bytes.Buffer
	if err := jpeg.Encode(&pictured, textured(2*originalSide, 200, 4), nil); err != nil {
		t.Fatal(err)
	}
	var small bytes.Buffer
	if err := jpeg.Encode(&small, textured(64, 64, 4), nil); err != nil {
		t.Fatal(err)
	}
	busy := true
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write(pictured.Bytes())
		case "/small":
			_, _ = w.Write(small.Bytes())
		case "/text":
			_, _ = w.Write([]byte("not a picture"))
		case "/api":
			if busy {
				busy = false
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			page := func(i int, path, license, artist string) map[string]any {
				return map[string]any{"title": path, "index": i, "imageinfo": []any{map[string]any{
					"thumburl": server.URL + path, "extmetadata": map[string]any{
						"LicenseShortName": map[string]any{"value": license},
						"Artist":           map[string]any{"value": artist},
					}}}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": map[string]any{
				"1": page(1, "/big", "CC BY", "a"),
				"2": page(2, "/gone", "CC0", "b"),
				"3": page(3, "/small", "CC0", "c"),
				"4": page(4, "/text", "CC0", "d"),
				"5": page(5, "/big", "CC0", "<a href=x>e</a>"),
				"6": page(6, "/big", "CC0", "f"),
				"7": page(7, "/big", "CC0", "g"),
				"8": map[string]any{"title": "no file", "index": 8},
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	api, p, b := commonsAPI, pause, backoff
	commonsAPI, pause, backoff = server.URL+"/api", 0, time.Millisecond
	defer func() { commonsAPI, pause, backoff = api, p, b }()

	dir := t.TempDir()
	out, err := execute("corpus", "fetch", "--dir", dir, "--per-set", "1")
	if err != nil {
		t.Fatal(err, out)
	}
	if !strings.Contains(out, "tune 1, held-out 1") {
		t.Errorf("output:\n%s", out)
	}
	var all []photo
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Artist != "e" || all[0].Set == all[1].Set || all[0].Width != originalSide {
		t.Errorf("manifest %+v", all)
	}

	commonsAPI = server.URL + "/text"
	if _, err := execute("corpus", "fetch", "--dir", dir); err == nil {
		t.Error("an answer that is not JSON is accepted")
	}
	commonsAPI = server.URL + "/gone"
	if _, err := execute("corpus", "fetch", "--dir", dir); err == nil {
		t.Error("a missing service is accepted")
	}
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := execute("corpus", "fetch", "--dir", filepath.Join(repo, "photos")); err == nil {
		t.Error("a directory inside a repository is accepted")
	}
}

func TestMainExits(t *testing.T) {
	code, exit, args := 0, osExit, os.Args
	defer func() { osExit, os.Args = exit, args }()
	osExit = func(c int) { code = c }
	os.Args = []string{"qualitybench", "run"}
	main()
	if code != 1 {
		t.Errorf("exit %d without --dir", code)
	}
}
