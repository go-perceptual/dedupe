// Which member of a group of similar media is the best one.
//
// The rule is an ordered list of criteria: the first decides, a tie goes to
// the next, and members that tie on all of them keep the order they had,
// largest first. That is dupeGuru's "reprioritize" rule
// (https://dupeguru.voltaicideas.net/help/en/reprioritize.html).
//
// ⛔ Every criterion reads what the file DECLARES: its header and, for a
// recording or a video, the sizes and durations of its samples. None of them
// can tell that a picture was enlarged, that a lossy file was saved again in a
// lossless format or at a higher bitrate. The Reason says so beside the
// choice instead of claiming otherwise.
//
// ⛔ A format or codec this file does not know is UNKNOWN, never worst: the
// criteria that would need it are skipped for its whole group. To teach it a
// new one, add to the tables: imageHeaders, losslessCodecs or lossyCodecs, an
// efficiency table. A new kind of media adds a measurer and a list of
// criteria.

package find

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	_ "image/gif"  // register the header readers
	_ "image/jpeg" // register the header readers
	_ "image/png"  // register the header readers

	"github.com/go-avkit/avkit/container"
	"github.com/go-avkit/decode"
)

// Properties are the measured properties of one file, the ones ranking reads.
//
// ⛔ A zero value (0 or "") means UNKNOWN, never "none": nothing here is
// estimated.
type Properties struct {
	// Width and Height are the declared dimensions of a picture or a video.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// Duration is the length of the ranked audio or video track, in seconds.
	Duration float64 `json:"duration,omitempty"`
	// Codec is the image format ("jpeg", "png", "gif") or the track's codec
	// as the container names it ("avc1", "hvc1", "mp4a", "Opus", "fLaC"...).
	Codec string `json:"codec,omitempty"`
	// Compression is "lossless" or "lossy".
	Compression string `json:"compression,omitempty"`
	// Color is "color", "gray" or "palette", for a picture.
	Color string `json:"color,omitempty"`
	// BitDepth is the bits per sample.
	BitDepth int `json:"bitDepth,omitempty"`
	// JPEGQuantSum is the sum of the first component's quantiser steps: a
	// smaller sum is a finer quantisation.
	JPEGQuantSum int `json:"jpegQuantSum,omitempty"`
	// JPEGQuality is set only when that table is exactly the standard's
	// example table scaled as libjpeg scales it at this quality.
	JPEGQuality int `json:"jpegQuality,omitempty"`
	// SampleRate (Hz) and Channels describe a recording.
	SampleRate int `json:"sampleRate,omitempty"`
	Channels   int `json:"channels,omitempty"`
	// Bitrate is the bits per second of the ranked track alone: other tracks
	// and metadata are not counted.
	Bitrate int64 `json:"bitrate,omitempty"`
	// FrameRate is a video's frames per second.
	FrameRate float64 `json:"frameRate,omitempty"`
}

// The codes of Reason.Code.
const (
	ReasonIdentical        = "identical"         // the bytes are the same
	ReasonDuration         = "duration"          // full length against a shorter one
	ReasonPixels           = "pixels"            // more pixels
	ReasonColor            = "color"             // colour against grey
	ReasonCompression      = "compression"       // lossless, then lossy, then palette
	ReasonJPEGQuantisation = "jpeg-quantisation" // finer JPEG quantiser tables
	ReasonBitDepth         = "bit-depth"         // more bits per sample
	ReasonChannels         = "channels"          // more audio channels
	ReasonSampleRate       = "sample-rate"       // higher sample rate
	ReasonBitrate          = "bitrate"           // higher bitrate for its codec
	ReasonFrameRate        = "frame-rate"        // higher frame rate
	ReasonSize             = "size"              // measured equal: larger file
	ReasonPath             = "path"              // equal in all: first path
	ReasonUnknown          = "unknown"           // could not be told: order by size
)

// Reason says why a group's first file is first, against the second.
type Reason struct {
	// Code is one of the Reason constants.
	Code string `json:"code"`
	// Text is the same for a person, with the two measured values.
	Text string `json:"text"`
	// Caveats are what the choice does not establish.
	Caveats []string `json:"caveats,omitempty"`
}

// criterion is one step of the ordered comparison. value returns a number
// where larger is better, and false when the property is unknown.
type criterion struct {
	code   string
	name   string
	caveat string
	value  func(*Properties) (float64, bool)
	text   func(a, b *Properties) string
}

// rankers gives the ordered criteria of each kind of group. A kind that is not
// here keeps the order it had.
var rankers = map[string]func(members []*Properties) []criterion{
	"near":  imageCriteria,
	"audio": audioCriteria,
	"video": videoCriteria,
}

// measurers reads the properties of each kind of media.
var measurers = map[Kind]func(path string) *Properties{
	KindImage: measureImage,
	KindAudio: func(p string) *Properties { return measureTrack(p, decode.FirstAudioTrack) },
	KindVideo: func(p string) *Properties { return measureTrack(p, decode.FirstVideoTrack) },
}

var pixelCriterion = criterion{
	code: ReasonPixels, name: "dimensions",
	caveat: "an upscaled copy is not detected: more pixels do not prove more detail",
	value: func(p *Properties) (float64, bool) {
		return float64(p.Width) * float64(p.Height), p.Width > 0 && p.Height > 0
	},
	text: func(a, b *Properties) string {
		return fmt.Sprintf("%dx%d vs %dx%d", a.Width, a.Height, b.Width, b.Height)
	},
}

var bitDepthCriterion = criterion{
	code: ReasonBitDepth, name: "bit depth",
	caveat: "a file converted to a greater bit depth is not detected",
	value: func(p *Properties) (float64, bool) {
		// A lossy recording has no bit depth: nothing to compare.
		if p.Width == 0 && p.Compression == "lossy" {
			return 0, true
		}
		return float64(p.BitDepth), p.BitDepth > 0
	},
	text: func(a, b *Properties) string { return fmt.Sprintf("%d-bit vs %d-bit", a.BitDepth, b.BitDepth) },
}

func imageCriteria([]*Properties) []criterion {
	return []criterion{
		pixelCriterion,
		{
			code: ReasonColor, name: "colour type",
			value: func(p *Properties) (float64, bool) {
				if p.Color == "gray" {
					return 0, true
				}
				return 1, p.Color != ""
			},
			text: func(a, b *Properties) string { return a.Color + " vs " + b.Color },
		},
		{
			code: ReasonCompression, name: "compression",
			caveat: "a lossless file made from a lossy one is not detected",
			value: func(p *Properties) (float64, bool) {
				switch {
				case p.Color == "palette":
					return 0, true
				case p.Compression == "lossy":
					return 1, true
				}
				return 2, p.Compression == "lossless"
			},
			text: func(a, b *Properties) string { return describeImage(a) + " vs " + describeImage(b) },
		},
		{
			code: ReasonJPEGQuantisation, name: "JPEG quantisation",
			caveat: "a re-save at a finer quantisation is not detected",
			value: func(p *Properties) (float64, bool) {
				if p.Codec != "jpeg" {
					// A lossless file never ties a JPEG on compression, so it
					// is only ever compared with another one. Another lossy
					// format has quantisers this cannot read.
					return 0, p.Compression == "lossless"
				}
				return -float64(p.JPEGQuantSum), p.JPEGQuantSum > 0
			},
			text: func(a, b *Properties) string {
				return "finer quantisation, " + describeQuant(a) + " vs " + describeQuant(b)
			},
		},
		bitDepthCriterion,
	}
}

func describeImage(p *Properties) string {
	if p.Color == "palette" {
		return "palette " + p.Codec
	}
	return p.Compression + " " + p.Codec
}

func describeQuant(p *Properties) string {
	if p.JPEGQuality > 0 {
		return fmt.Sprintf("quality %d", p.JPEGQuality)
	}
	return fmt.Sprintf("table sum %d", p.JPEGQuantSum)
}

// durationCriterion puts a full-length copy before an excerpt, whatever the
// excerpt's bitrate. "Full length" is within 2 % (at least half a second) of
// the longest member: encoders pad and trim by that much.
func durationCriterion(members []*Properties) criterion {
	longest := 0.0
	for _, p := range members {
		if p != nil {
			longest = max(longest, p.Duration)
		}
	}
	return criterion{
		code: ReasonDuration, name: "duration",
		value: func(p *Properties) (float64, bool) {
			if p.Duration >= longest-math.Max(0.5, 0.02*longest) {
				return 1, p.Duration > 0
			}
			return 0, p.Duration > 0
		},
		text: func(a, b *Properties) string {
			return fmt.Sprintf("full length: %.1f s vs %.1f s", a.Duration, b.Duration)
		},
	}
}

// How much a codec gets out of a bit, relative to the oldest of its medium.
//
// ⛔ A convention for ORDERING, not a measurement of these files. For video,
// HEVC is given 1.5 against AVC (published figures are 25 % to 50 % better
// compression, https://en.wikipedia.org/wiki/High_Efficiency_Video_Coding);
// the audio factors are this tool's own choice. A codec that is not listed
// has no factor, so its bitrate is not compared at all.
var (
	videoEfficiency = map[string]float64{"avc1": 1, "avc3": 1, "hvc1": 1.5, "hev1": 1.5}
	audioEfficiency = map[string]float64{"mp3": 1, "mp1/mp2/mp3": 1, "mp4a": 1.3, "Opus": 1.5}
)

func bitrateCriterion(factors map[string]float64) criterion {
	return criterion{
		code: ReasonBitrate, name: "bitrate",
		caveat: "a re-encode at a higher bitrate is not detected",
		value: func(p *Properties) (float64, bool) {
			if p.Compression == "lossless" {
				return 0, true // its size says nothing about quality
			}
			f := factors[p.Codec]
			return float64(p.Bitrate) * f, f > 0 && p.Bitrate > 0
		},
		text: func(a, b *Properties) string {
			return fmt.Sprintf("%s %d kbit/s vs %s %d kbit/s", a.Codec, a.Bitrate/1000, b.Codec, b.Bitrate/1000)
		},
	}
}

func videoCriteria(members []*Properties) []criterion {
	return []criterion{
		durationCriterion(members),
		pixelCriterion,
		bitrateCriterion(videoEfficiency),
		{
			code: ReasonFrameRate, name: "frame rate",
			caveat: "an interpolated frame rate is not detected",
			value: func(p *Properties) (float64, bool) {
				return math.Round(p.FrameRate * 100), p.FrameRate > 0
			},
			text: func(a, b *Properties) string {
				return fmt.Sprintf("%.2f fps vs %.2f fps", a.FrameRate, b.FrameRate)
			},
		},
	}
}

func audioCriteria(members []*Properties) []criterion {
	number := func(code, name, unit, caveat string, get func(*Properties) int) criterion {
		return criterion{
			code: code, name: name, caveat: caveat,
			value: func(p *Properties) (float64, bool) { return float64(get(p)), get(p) > 0 },
			text:  func(a, b *Properties) string { return fmt.Sprintf("%d %s vs %d %s", get(a), unit, get(b), unit) },
		}
	}
	return []criterion{
		durationCriterion(members),
		{
			code: ReasonCompression, name: "compression",
			caveat: "a lossless file made from a lossy one is not detected",
			value: func(p *Properties) (float64, bool) {
				if p.Compression == "lossless" {
					return 1, true
				}
				return 0, p.Compression == "lossy"
			},
			text: func(a, b *Properties) string {
				return a.Compression + " " + a.Codec + " vs " + b.Compression + " " + b.Codec
			},
		},
		number(ReasonChannels, "channels", "channel(s)", "an upmixed recording is not detected",
			func(p *Properties) int { return p.Channels }),
		bitrateCriterion(audioEfficiency),
		number(ReasonSampleRate, "sample rate", "Hz", "an upsampled recording is not detected",
			func(p *Properties) int { return p.SampleRate }),
		bitDepthCriterion,
	}
}

// rank reorders g.Files best first and sets g.Reason.
//
// ⛔ A criterion counts only when it is known for EVERY member. Skipping it
// for one pair and applying it to another would make the order depend on which
// pairs the sort happened to compare.
func rank(g *Group, criteria []criterion) {
	var usable []criterion
	var unknown []string // names of the skipped criteria
	var unknownAt []int  // and each one's place among the usable ones
	for _, c := range criteria {
		known := !slices.ContainsFunc(g.Files, func(f File) bool {
			if f.Properties == nil {
				return true
			}
			_, ok := c.value(f.Properties)
			return !ok
		})
		if known {
			usable = append(usable, c)
		} else {
			unknown = append(unknown, c.name)
			unknownAt = append(unknownAt, len(usable))
		}
	}

	sort.SliceStable(g.Files, func(i, j int) bool {
		for _, c := range usable {
			a, _ := c.value(g.Files[i].Properties)
			b, _ := c.value(g.Files[j].Properties)
			if a != b {
				return a > b
			}
		}
		return false
	})

	best, next := g.Files[0], g.Files[1]
	for i, c := range usable {
		a, _ := c.value(best.Properties)
		b, _ := c.value(next.Properties)
		if a == b {
			continue
		}
		r := Reason{Code: c.code, Text: c.text(best.Properties, next.Properties)}
		if c.caveat != "" {
			r.Caveats = append(r.Caveats, c.caveat)
		}
		if c.code == ReasonPixels && worseAtSameCodec(g.Files) {
			r.Caveats = append(r.Caveats, "another member is compressed less than the kept one")
		}
		for k, name := range unknown {
			if unknownAt[k] <= i {
				r.Caveats = append(r.Caveats, name+" not compared: unknown for some files")
			}
		}
		g.Reason = r
		return
	}

	switch {
	case len(unknown) > 0:
		g.Reason = Reason{Code: ReasonUnknown,
			Text: "quality unknown (" + strings.Join(unknown, ", ") + " unreadable); order by size then path"}
	case best.Size != next.Size:
		g.Reason = Reason{Code: ReasonSize,
			Text: fmt.Sprintf("measured properties equal; larger file: %d bytes vs %d bytes", best.Size, next.Size)}
	default:
		g.Reason = Reason{Code: ReasonPath, Text: "measured properties and size equal; first path in order"}
	}
}

// worseAtSameCodec says whether a member other than the first, in the same
// codec, has a finer quantiser or a higher bitrate than the first.
func worseAtSameCodec(files []File) bool {
	best := files[0].Properties
	return slices.ContainsFunc(files[1:], func(f File) bool {
		p := f.Properties
		if p == nil || p.Codec != best.Codec {
			return false
		}
		return (p.JPEGQuantSum > 0 && p.JPEGQuantSum < best.JPEGQuantSum) || (best.Bitrate > 0 && p.Bitrate > best.Bitrate)
	})
}

// rankResult measures the members of the perceptual groups and puts the best
// one first in each. Exact groups are identical by definition: their order,
// largest then path, is left alone and nothing is read.
func rankResult(ctx context.Context, res *Result, workers int) {
	for i := range res.Exact {
		res.Exact[i].Reason = Reason{Code: ReasonIdentical, Text: "identical bytes; first path in order"}
	}

	lists := [][]Group{res.Near, res.Audio, res.Video}
	var todo []File
	seen := map[string]bool{}
	for _, groups := range lists {
		for _, g := range groups {
			for _, f := range g.Files {
				if !seen[f.Path] {
					seen[f.Path] = true
					todo = append(todo, f)
				}
			}
		}
	}
	props := measureAll(ctx, todo, workers)

	for _, groups := range lists {
		for i := range groups {
			g := &groups[i]
			members := make([]*Properties, len(g.Files))
			for k := range g.Files {
				g.Files[k].Properties = props[g.Files[k].Path]
				members[k] = g.Files[k].Properties
			}
			var criteria []criterion
			if r := rankers[g.Kind]; r != nil {
				criteria = r(members)
			}
			rank(g, criteria)
		}
		// What can be recovered depends on which file is first.
		sort.SliceStable(groups, func(i, j int) bool {
			return groups[i].Recoverable() > groups[j].Recoverable()
		})
	}
}

// measureAll reads the properties of every file, in parallel.
//
// A file that cannot be measured has none: it is ranked as unknown, not
// reported as an error, since it is already in its group.
func measureAll(ctx context.Context, files []File, workers int) map[string]*Properties {
	if workers < 1 {
		workers = runtime.NumCPU()
	}
	type outcome struct {
		path string
		p    *Properties
	}
	in := make(chan File)
	out := make(chan outcome)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range in {
				var p *Properties
				if m := measurers[f.Media]; m != nil {
					p = m(f.Path)
				}
				out <- outcome{f.Path, p}
			}
		}()
	}
	go func() {
		feed(ctx, in, files)
		close(in)
		wg.Wait()
		close(out)
	}()
	props := map[string]*Properties{}
	for o := range out {
		props[o.path] = o.p
	}
	return props
}

// imageHeaders reads, per image format, what image.DecodeConfig does not say.
// r is at the start of the file.
var imageHeaders = map[string]func(r io.Reader, p *Properties){
	"jpeg": jpegProperties,
	"png":  pngProperties,
	"gif": func(_ io.Reader, p *Properties) {
		p.Compression, p.BitDepth = "lossless", 8
	},
}

func measureImage(path string) *Properties {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	cfg, format, err := image.DecodeConfig(file)
	if err != nil {
		return nil
	}
	p := &Properties{Width: cfg.Width, Height: cfg.Height, Codec: format, Color: colorOf(cfg.ColorModel)}
	if read := imageHeaders[format]; read != nil {
		if _, err := file.Seek(0, io.SeekStart); err == nil {
			read(file, p)
		}
	}
	return p
}

// colorOf names a colour model; "" for one it does not know.
func colorOf(m color.Model) string {
	if pal, ok := m.(color.Palette); ok {
		return paletteColor(pal)
	}
	switch m {
	case color.GrayModel, color.Gray16Model:
		return "gray"
	case color.YCbCrModel, color.NYCbCrAModel, color.CMYKModel,
		color.RGBAModel, color.NRGBAModel, color.RGBA64Model, color.NRGBA64Model:
		return "color"
	}
	return ""
}

func jpegProperties(r io.Reader, p *Properties) {
	p.Compression = "lossy"
	if j, err := readJPEGInfo(r); err == nil {
		p.BitDepth, p.JPEGQuantSum, p.JPEGQuality = j.precision, j.quantSum(), j.ijgQuality()
	}
}

func pngProperties(r io.Reader, p *Properties) {
	p.Compression = "lossless"
	var head [26]byte // signature, IHDR length and name, width, height, depth, colour type
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return
	}
	p.BitDepth = int(head[24])
	switch head[25] {
	case 0, 4: // grey, grey with alpha (image/png models the latter as RGBA)
		p.Color = "gray"
	case 3:
		p.BitDepth = 8 // the depth is the index's; palette entries are 8-bit
	}
}

// paletteColor is "gray" for a palette of greys and "palette" otherwise. An
// empty palette (a GIF with only per-frame tables) is "palette": nothing says
// it is grey.
func paletteColor(pal color.Palette) string {
	for _, c := range pal {
		if r, g, b, _ := c.RGBA(); r != g || g != b {
			return "palette"
		}
	}
	if len(pal) == 0 {
		return "palette"
	}
	return "gray"
}

// measureTrack reads one track of an audio or video file through go-avkit,
// the reader the perceptual passes used on it. No sample is decoded.
func measureTrack(path string, first func(*container.Reader) (uint32, error)) *Properties {
	r, closeFile, err := container.OpenFile(path)
	if err != nil {
		return nil
	}
	defer closeFile()
	id, err := first(r)
	if err != nil {
		return nil
	}
	cfg, err := r.TrackConfig(id)
	if err != nil {
		return nil
	}
	p := &Properties{
		Width: cfg.Width, Height: cfg.Height, Codec: cfg.Codec,
		SampleRate: cfg.SampleRate, Channels: cfg.Channels,
		Compression: compressionOf(cfg.Codec),
	}
	samples, err := r.Samples(id)
	if err != nil {
		return p
	}
	measureSamples(p, cfg, samples)
	return p
}

// The codecs that keep every sample, and those that do not. A codec in neither
// is unknown.
var (
	losslessCodecs = []string{"fLaC", "alac", "mlpa", "ipcm", "fpcm", "raw "}
	lossyCodecs    = []string{"mp3", "mp1/mp2/mp3", "mp4a", "Opus", "ac-3", "ec-3", "avc1", "avc3", "hvc1", "hev1"}
)

func compressionOf(codec string) string {
	switch {
	case slices.Contains(losslessCodecs, codec):
		return "lossless"
	case slices.Contains(lossyCodecs, codec):
		return "lossy"
	}
	return ""
}

// measureSamples fills what the sample table says: duration, bitrate, frame
// rate, and the bit depth of a lossless recording.
func measureSamples(p *Properties, cfg container.TrackConfig, samples []container.Sample) {
	var bytes, ticks int64
	for _, s := range samples {
		bytes += int64(len(s.Data))
		ticks += int64(s.Duration)
	}
	if cfg.Timescale > 0 && ticks > 0 {
		p.Duration = float64(ticks) / float64(cfg.Timescale)
		p.Bitrate = int64(float64(bytes) * 8 / p.Duration)
		if p.Width > 0 {
			p.FrameRate = float64(len(samples)) / p.Duration
		}
	}
	switch cfg.Codec {
	case "fLaC":
		p.BitDepth = flacBitDepth(cfg.CodecConfig)
	case "alac": // ALACSpecificConfig: frameLength(4), version(1), bitDepth(1)
		if len(cfg.CodecConfig) > 5 {
			p.BitDepth = int(cfg.CodecConfig[5])
		}
	case "ipcm", "fpcm", "raw ":
		// The width is derived as media does: valid while a duration counts
		// frames.
		if ch := int64(cfg.Channels); ch > 0 && int(cfg.Timescale) == cfg.SampleRate && ticks > 0 && bytes%(ticks*ch) == 0 {
			p.BitDepth = int(8 * bytes / (ticks * ch))
		}
	}
}

// flacBitDepth reads bits per sample from a FLAC STREAMINFO, given either the
// whole "fLaC" stream head or the metadata blocks alone. 0 when it is neither.
func flacBitDepth(b []byte) int {
	if len(b) >= 4 && string(b[:4]) == "fLaC" {
		b = b[4:]
	}
	// block header (type in the low 7 bits, 24-bit length), then STREAMINFO:
	// block sizes (4), frame sizes (6), rate:20 channels:3 bits:5 ...
	if len(b) < 4+34 || b[0]&0x7f != 0 {
		return 0
	}
	v := binary.BigEndian.Uint32(b[4+10:])
	return int(v>>4&0x1f) + 1
}
