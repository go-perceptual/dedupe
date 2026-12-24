package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "image/jpeg" // the downloads are JPEG

	"golang.org/x/image/draw"
)

// Where the photographs come from: Wikimedia Commons quality images whose
// copyright licence statement (P275) is CC0 (Q6938433). The licence of each
// file is read again from its page before it is kept.
// Replaced by tests: the service and the waits that keep a fetch polite.
var (
	commonsAPI = "https://commons.wikimedia.org/w/api.php"
	pause      = time.Second
	backoff    = 20 * time.Second
)

const (
	userAgent = "qualitybench-corpus-fetch/0.1"

	// downloadWidth is a thumbnail width Commons serves; originalSide is the
	// longer side of the picture kept. Reducing by about three removes the
	// camera's own JPEG blocks and demosaicing, which makes the kept file a
	// clean original for this purpose.
	downloadWidth = 3840
	originalSide  = 1280
	maxDownload   = 40 << 20
)

// One artist gives at most perArtist pictures, all to the same set.
const (
	perArtist  = 3
	maxResults = 2000
)

type photo struct {
	File    string `json:"file"`
	Set     string `json:"set"`
	Title   string `json:"title"`
	Page    string `json:"page"`
	License string `json:"license"`
	Artist  string `json:"artist"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	SHA256  string `json:"sha256"`
}

type searchAnswer struct {
	Query struct {
		Pages map[string]struct {
			Title     string `json:"title"`
			Index     int    `json:"index"`
			ImageInfo []struct {
				ThumbURL       string `json:"thumburl"`
				DescriptionURL string `json:"descriptionurl"`
				Width          int    `json:"width"`
				Height         int    `json:"height"`
				ExtMetadata    map[string]struct {
					Value any `json:"value"`
				} `json:"extmetadata"`
			} `json:"imageinfo"`
		} `json:"pages"`
	} `json:"query"`
}

func get(ctx context.Context, u string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload))
		resp.Body.Close()
		switch {
		case err != nil:
			return nil, err
		case resp.StatusCode == http.StatusOK:
			return b, nil
		case resp.StatusCode == http.StatusTooManyRequests && attempt < 6:
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * backoff):
			}
		default:
			return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
		}
	}
}

func fetchCorpus(ctx context.Context, dir string, perSet int, log io.Writer) error {
	if err := refuseInsideGit(dir); err != nil {
		return err
	}
	for _, s := range []string{"tune", "held"} {
		if err := os.MkdirAll(filepath.Join(dir, s), 0o755); err != nil {
			return err
		}
	}
	var all []photo
	count := map[string]int{}
	setOf := map[string]string{} // by artist, so that no series spans both sets
	taken := map[string]int{}    // by artist
	n := 0
	for offset := 0; offset < maxResults && (count["tune"] < perSet || count["held"] < perSet); offset += 50 {
		q := url.Values{
			"action": {"query"}, "format": {"json"}, "generator": {"search"},
			"gsrsearch":    {"haswbstatement:P275=Q6938433 incategory:Quality_images filemime:image/jpeg filew:>3900"},
			"gsrnamespace": {"6"}, "gsrlimit": {"50"}, "gsroffset": {fmt.Sprint(offset)},
			"prop": {"imageinfo"}, "iiprop": {"url|size|extmetadata"}, "iiurlwidth": {fmt.Sprint(downloadWidth)},
		}
		b, err := get(ctx, commonsAPI+"?"+q.Encode())
		if err != nil {
			return err
		}
		var a searchAnswer
		if err := json.Unmarshal(b, &a); err != nil {
			return err
		}
		ids := make([]string, 0, len(a.Query.Pages))
		for id := range a.Query.Pages {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return a.Query.Pages[ids[i]].Index < a.Query.Pages[ids[j]].Index })
		for _, id := range ids {
			p := a.Query.Pages[id]
			if len(p.ImageInfo) == 0 {
				continue
			}
			info := p.ImageInfo[0]
			license := fmt.Sprint(info.ExtMetadata["LicenseShortName"].Value)
			artist := stripTags(fmt.Sprint(info.ExtMetadata["Artist"].Value))
			if license != "CC0" || info.ThumbURL == "" || taken[artist] == perArtist {
				continue
			}
			set := setOf[artist]
			if set == "" {
				set = "tune"
				if count["held"] < count["tune"] {
					set = "held"
				}
			}
			if count[set] == perSet {
				continue
			}
			data, err := get(ctx, info.ThumbURL)
			if err != nil {
				fmt.Fprintf(log, "skipped %s: %v\n", p.Title, err)
				continue
			}
			name := filepath.Join(set, fmt.Sprintf("%03d.png", n))
			w, h, sum, err := keep(data, filepath.Join(dir, name))
			if err != nil {
				fmt.Fprintf(log, "skipped %s: %v\n", p.Title, err)
				continue
			}
			all = append(all, photo{File: name, Set: set, Title: p.Title, Page: info.DescriptionURL, License: license,
				Artist: artist, Width: w, Height: h, SHA256: sum})
			fmt.Fprintf(log, "%s %dx%d %s\n", name, w, h, p.Title)
			count[set]++
			setOf[artist] = set
			taken[artist]++
			n++
			time.Sleep(pause)
		}
	}
	fmt.Fprintf(log, "tune %d, held-out %d\n", count["tune"], count["held"])
	return writeJSON(filepath.Join(dir, "manifest.json"), all)
}

// writeJSON leaves no file behind for a value that cannot be written.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func stripTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>':
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// keep reduces a download to originalSide and writes it as PNG.
func keep(data []byte, path string) (int, int, string, error) {
	cfg, _, err := image.DecodeConfig(strings.NewReader(string(data)))
	if err != nil {
		return 0, 0, "", fmt.Errorf("reading the header: %w", err)
	}
	if cfg.Width*cfg.Height > 40_000_000 {
		return 0, 0, "", errors.New("too large to decode")
	}
	src, _, err := image.Decode(strings.NewReader(string(data)))
	if err != nil {
		return 0, 0, "", fmt.Errorf("decoding the pixels: %w", err)
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	long := max(w, h)
	if long < 2*originalSide {
		return 0, 0, "", errors.New("download too small to be reduced cleanly")
	}
	dst := image.NewRGBA(image.Rect(0, 0, w*originalSide/long, h*originalSide/long))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	f, err := os.Create(path)
	if err != nil {
		return 0, 0, "", err
	}
	defer f.Close()
	hash := sha256.New()
	if err := png.Encode(io.MultiWriter(f, hash), dst); err != nil {
		return 0, 0, "", err
	}
	return dst.Bounds().Dx(), dst.Bounds().Dy(), hex.EncodeToString(hash.Sum(nil)), f.Close()
}

// refuseInsideGit keeps photographs out of repositories.
func refuseInsideGit(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for d := abs; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return fmt.Errorf("%s is inside the repository %s: pictures stay outside git", abs, d)
		}
		if filepath.Dir(d) == d {
			return nil
		}
	}
}
