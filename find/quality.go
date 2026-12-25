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
	// Indexed says the file stores indices into a palette, a palette of greys
	// included: Color then says whether it is grey.
	Indexed bool `json:"indexed,omitempty"`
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
	// Frames is how many frames a picture file holds: more than one is an
	// animation.
	Frames int `json:"frames,omitempty"`
	// Transparency is "used" when a pixel of the picture (of its first frame)
	// is not opaque, "none" when all are.
	Transparency string `json:"transparency,omitempty"`
	// ColorContent is "color" or "gray" after what the pixels show, when they
	// were looked at: Color is only the type the file declares.
	ColorContent string `json:"colorContent,omitempty"`
	// Sound is "yes" when a video file has a sound track, "none" when not.
	Sound string `json:"sound,omitempty"`

	// mayBeTransparent: the header allows transparency, so only the pixels tell.
	mayBeTransparent bool
	// colorUnread: the pixels were asked for their colour and could not say.
	colorUnread bool
	// framesAtLeast: the file is damaged, and Frames counts what could be read.
	framesAtLeast bool
	// faintTransparency: some pixels are not opaque, too few to count.
	faintTransparency bool
}

// The codes of Reason.Code.
const (
	ReasonIdentical        = "identical"         // the bytes are the same
	ReasonDuration         = "duration"          // full length against a shorter one
	ReasonPixels           = "pixels"            // more pixels
	ReasonAnimation        = "animation"         // an animation against a still
	ReasonTransparency     = "transparency"      // transparency against none
	ReasonSound            = "sound"             // a video with sound against a silent one
	ReasonColor            = "color"             // colour against grey
	ReasonCompression      = "compression"       // lossless before lossy or palette
	ReasonJPEGQuantisation = "jpeg-quantisation" // finer JPEG quantiser tables
	ReasonBitDepth         = "bit-depth"         // more bits per sample
	ReasonChannels         = "channels"          // more audio channels
	ReasonSampleRate       = "sample-rate"       // higher sample rate
	ReasonBitrate          = "bitrate"           // higher bitrate for its codec
	ReasonFrameRate        = "frame-rate"        // higher frame rate
	ReasonSize             = "size"              // measured equal: larger file
	ReasonPath             = "path"              // equal in all: first path
	ReasonUnknown          = "unknown"           // could not be told: order by size
	ReasonUndecided        = "undecided"         // measures disagree: keep nothing
	ReasonDamaged          = "damaged"           // a whole file against a damaged one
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
	// comparable says whether the two values mean the same thing, when it is
	// not always so: a caveat must not compare what cannot be.
	comparable func(a, b *Properties) bool
	// feature marks something a copy holds or has more of, whose loss cannot be
	// weighed against the other criteria; see conflict.
	feature bool
	// has says whether p is known to hold the feature, or anything of what is
	// measured. nil: a known value above zero.
	has func(*Properties) bool
	// partial: a value that is not fully known is still a lower bound.
	partial bool
	// clear says whether a is so much better than b that a feature of b does not
	// settle which of the two is wanted. nil: never.
	clear func(a, b *Properties) bool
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

// pixelTolerance is the share of the largest member's pixels a member may lack
// and still count as the same size: a 1080-line video stored as 1088 lines is
// 0.74 % more, a picture one pixel wider 0.3 %.
const pixelTolerance = 0.01

const upscaleCaveat = "an upscaled copy is not detected: more pixels do not prove more detail"

// pixelCriterion compares every member with the group's largest, never two
// members with each other: a tolerance between pairs is not transitive.
func pixelCriterion(members []*Properties) criterion {
	area := func(p *Properties) float64 { return float64(p.Width) * float64(p.Height) }
	largest := 0.0
	for _, p := range members {
		if p != nil {
			largest = max(largest, area(p))
		}
	}
	return criterion{
		code: ReasonPixels, name: "dimensions", caveat: upscaleCaveat,
		clear: twice(area), // "far fewer pixels": at most half
		value: func(p *Properties) (float64, bool) {
			v := area(p)
			if v >= largest*(1-pixelTolerance) {
				v = largest
			}
			return v, p.Width > 0 && p.Height > 0
		},
		text: func(a, b *Properties) string {
			return fmt.Sprintf("%dx%d vs %dx%d", a.Width, a.Height, b.Width, b.Height)
		},
	}
}

// presence is a criterion on something a file holds or does not: yes before no.
func presence(code, name, caveat string, get func(*Properties) (has, known bool), text func(a, b *Properties) string) criterion {
	return criterion{
		code: code, name: name, caveat: caveat, text: text, feature: true,
		value: func(p *Properties) (float64, bool) {
			has, known := get(p)
			if has {
				return 1, known
			}
			return 0, known
		},
	}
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
	text:       func(a, b *Properties) string { return fmt.Sprintf("%d-bit vs %d-bit", a.BitDepth, b.BitDepth) },
	comparable: func(a, b *Properties) bool { return a.BitDepth > 0 && b.BitDepth > 0 },
}

// colourOf is "color" or "gray": what the pixels show when they were looked at,
// else what the declared type allows. "" is unknown.
func colourOf(p *Properties) string {
	switch {
	case p.colorUnread:
		return ""
	case p.ColorContent != "":
		return p.ColorContent
	case p.Color == "palette":
		return "color"
	}
	return p.Color
}

// holds says whether a member of the group answers yes.
func holds(members []*Properties, is func(*Properties) bool) bool {
	return slices.ContainsFunc(members, func(p *Properties) bool { return p != nil && is(p) })
}

func isPalette(p *Properties) bool { return p.Indexed || p.Color == "palette" }
func isLossy(p *Properties) bool   { return p.Compression == "lossy" }

// paletteAgainstLossy: the group holds both an indexed file and a lossy one.
// Either may have been made from the other, so neither ranks above.
func paletteAgainstLossy(members []*Properties) bool {
	return holds(members, isPalette) && holds(members, isLossy)
}

const paletteCaveat = "compression is not compared between indexed (palette) and lossy files: which was made from the other cannot be told"

func imageCriteria(members []*Properties) []criterion {
	mixed := paletteAgainstLossy(members)
	// Among indexed and lossy files, an indexed one ties the finest JPEG: it
	// ranks neither above nor below it, and the coarser JPEGs stay behind.
	finest := math.Inf(-1)
	for _, p := range members {
		if p != nil && p.Codec == "jpeg" && p.JPEGQuantSum > 0 {
			finest = max(finest, -float64(p.JPEGQuantSum))
		}
	}
	lossless := func(p *Properties) (float64, bool) {
		if isPalette(p) || isLossy(p) {
			return 0, true
		}
		return 1, p.Compression == "lossless"
	}
	return []criterion{
		// A damaged file has lost what nobody can list.
		presence(ReasonDamaged, "integrity", "",
			func(p *Properties) (bool, bool) { return !p.framesAtLeast, true },
			func(a, b *Properties) string { return "a whole file vs a damaged one" }),
		// What a copy has lost comes first: no number of pixels brings it back.
		presence(ReasonAnimation, "animation", "",
			func(p *Properties) (bool, bool) { return p.Frames > 1, p.Frames > 0 },
			func(a, b *Properties) string { return fmt.Sprintf("%d frames vs %d", a.Frames, b.Frames) }),
		// A cut animation has lost frames, as a still has.
		{
			code: ReasonAnimation, name: "frame count", feature: true, partial: true,
			has:    func(p *Properties) bool { return p.Frames > 1 },
			caveat: "a duplicated or padded frame is not detected",
			value: func(p *Properties) (float64, bool) {
				return float64(p.Frames), p.Frames > 0 && !p.framesAtLeast
			},
			text: func(a, b *Properties) string { return describeFrames(a) + " frames vs " + describeFrames(b) },
		},
		presence(ReasonTransparency, "transparency", "",
			func(p *Properties) (bool, bool) { return p.Transparency == "used", p.Transparency != "" },
			func(a, b *Properties) string { return "transparent pixels vs none" }),
		pixelCriterion(members),
		presence(ReasonColor, "colour", "",
			func(p *Properties) (bool, bool) { return colourOf(p) == "color", colourOf(p) != "" },
			func(a, b *Properties) string { return colourOf(a) + " vs " + colourOf(b) }),
		{
			code: ReasonCompression, name: "compression",
			caveat: "a lossless file made from a lossy one is not detected",
			value:  lossless,
			clear:  clearlyOver(lossless),
			text:   func(a, b *Properties) string { return describeImage(a) + " vs " + describeImage(b) },
		},
		{
			code: ReasonJPEGQuantisation, name: "JPEG quantisation",
			has:    func(p *Properties) bool { return p.Codec == "jpeg" && p.JPEGQuantSum > 0 },
			caveat: "a re-save at a finer quantisation is not detected",
			value: func(p *Properties) (float64, bool) {
				switch {
				case mixed && isPalette(p):
					return finest, !math.IsInf(finest, -1)
				case p.Codec != "jpeg":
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
			comparable: func(a, b *Properties) bool { return a.Codec == "jpeg" && b.Codec == "jpeg" },
		},
		bitDepthCriterion,
	}
}

func describeFrames(p *Properties) string {
	if p.framesAtLeast {
		return fmt.Sprintf("at least %d", p.Frames)
	}
	return fmt.Sprint(p.Frames)
}

func describeImage(p *Properties) string {
	if isPalette(p) {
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
// excerpt's bitrate. "Full length" is within 2 % of the longest member, at least
// half a second and at most two.
//
// The bounds are this tool's convention: encoders pad and trim by fractions of a
// second, and a copy cut without re-encoding moves to a key frame, usually a
// second or two away. Without the upper bound, 2 % of a two-hour film would
// hide 144 missing seconds.
func durationCriterion(members []*Properties) criterion {
	longest := 0.0
	for _, p := range members {
		if p != nil {
			longest = max(longest, p.Duration)
		}
	}
	full := func(p *Properties) (float64, bool) {
		if p.Duration >= longest-math.Max(0.5, math.Min(2, 0.02*longest)) {
			return 1, p.Duration > 0
		}
		return 0, p.Duration > 0
	}
	return criterion{
		code: ReasonDuration, name: "duration",
		caveat: "the duration is what each file declares, and a file can declare more than it holds",
		value:  full,
		clear:  clearlyOver(full),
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
		comparable: func(a, b *Properties) bool { return isLossy(a) && isLossy(b) },
	}
}

func videoCriteria(members []*Properties) []criterion {
	return []criterion{
		durationCriterion(members),
		presence(ReasonSound, "sound", "a silent sound track is not detected",
			func(p *Properties) (bool, bool) { return p.Sound == "yes", p.Sound != "" },
			func(a, b *Properties) string { return "a sound track vs none" }),
		pixelCriterion(members),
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
	// Up to 44.1 kHz the sample rate is what can be heard, and a recording
	// below it has lost that, whatever it is stored in. Above it, the rate only
	// counts after everything else.
	audible := number(ReasonSampleRate, "sample rate", "Hz", "an upsampled recording is not detected",
		func(p *Properties) int { return p.SampleRate })
	audible.value = func(p *Properties) (float64, bool) {
		return float64(min(p.SampleRate, 44100)), p.SampleRate > 0
	}
	audible.clear = twice(func(p *Properties) float64 { return float64(min(p.SampleRate, 44100)) })
	channels := number(ReasonChannels, "channels", "channel(s)", "an upmixed recording is not detected",
		func(p *Properties) int { return p.Channels })
	channels.feature = true
	channels.has = func(p *Properties) bool { return p.Channels > 1 }
	lossless := func(p *Properties) (float64, bool) {
		if p.Compression == "lossless" {
			return 1, true
		}
		return 0, p.Compression == "lossy"
	}
	above := number(ReasonSampleRate, "sample rate above 44.1 kHz", "Hz", "an upsampled recording is not detected",
		func(p *Properties) int { return p.SampleRate })
	above.comparable = func(a, b *Properties) bool { return a.SampleRate >= 44100 && b.SampleRate >= 44100 }
	return []criterion{
		durationCriterion(members),
		channels,
		audible,
		{
			code: ReasonCompression, name: "compression",
			caveat: "a lossless file made from a lossy one is not detected",
			value:  lossless,
			clear:  clearlyOver(lossless),
			text: func(a, b *Properties) string {
				return a.Compression + " " + a.Codec + " vs " + b.Compression + " " + b.Codec
			},
		},
		bitrateCriterion(audioEfficiency),
		bitDepthCriterion,
		above,
	}
}

// rank reorders g.Files best first and sets g.Reason, which is ReasonUndecided
// when the first one must not be proposed.
//
// ⛔ A criterion counts only when it is known for EVERY member. Skipping it
// for one pair and applying it to another would make the order depend on which
// pairs the sort happened to compare.
func rank(g *Group, criteria []criterion) {
	var usable []criterion
	var unknown []string // names of the skipped criteria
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

	// Among the members that rank equal, one that may be proposed comes first:
	// the order they were found in must not be what leaves a group undecided.
	both := conflict(g.Files, criteria)
	// A file nothing is known about is never passed over that way.
	unread := slices.ContainsFunc(g.Files, func(f File) bool { return f.Properties == nil })
	moved := false
	for i := 1; i < len(g.Files); i++ {
		if !tied(g.Files[0], g.Files[i], usable) {
			continue
		}
		order := append([]File{g.Files[i]}, g.Files[:i]...)
		order = append(order, g.Files[i+1:]...)
		switch other := conflict(order, criteria); {
		case unread && both == "" && g.Files[i].Properties == nil:
			both = other
		case !unread && both != "" && other == "":
			g.Files, both, moved = order, "", true
		}
	}

	best, next := g.Files[0], g.Files[1]
	decided := -1
	for i, c := range usable {
		a, _ := c.value(best.Properties)
		b, _ := c.value(next.Properties)
		if a != b {
			decided = i
			break
		}
	}

	var r Reason
	switch {
	case both != "":
		r = Reason{Code: ReasonUndecided, Text: both}
	case decided >= 0:
		c := usable[decided]
		r = Reason{Code: c.code, Text: c.text(best.Properties, next.Properties)}
		if c.caveat != "" {
			r.Caveats = append(r.Caveats, c.caveat)
		}
	case len(unknown) > 0:
		order := "order by size then path"
		if moved {
			order = "first is one that lacks nothing another is known to have"
		}
		r = Reason{Code: ReasonUnknown,
			Text: "quality unknown (" + strings.Join(unknown, ", ") + " unreadable); " + order}
	case best.Size != next.Size:
		r = Reason{Code: ReasonSize,
			Text: fmt.Sprintf("measured properties equal; larger file: %d bytes vs %d bytes", best.Size, next.Size)}
	default:
		r = Reason{Code: ReasonPath, Text: "measured properties and size equal; first path in order"}
	}
	if both == "" {
		r.Caveats = append(r.Caveats, betterElsewhere(g.Files, usable)...)
	}
	for _, name := range unknown {
		r.Caveats = append(r.Caveats, name+" not compared: unknown for some files")
	}
	members := make([]*Properties, len(g.Files))
	for i, f := range g.Files {
		members[i] = f.Properties
	}
	if g.Kind == "near" && paletteAgainstLossy(members) {
		r.Caveats = append(r.Caveats, paletteCaveat)
	}
	for i, p := range members {
		if p != nil && p.faintTransparency {
			r.Caveats = append(r.Caveats, fmt.Sprintf("%s has a few transparent pixels (at most 1 in %d), counted as none",
				nameOf(g.Files, i), colorShare))
		}
	}
	g.Reason = r
}

// tied says whether no usable criterion puts one of a and b before the other.
func tied(a, b File, usable []criterion) bool {
	return !slices.ContainsFunc(usable, func(c criterion) bool {
		x, _ := c.value(a.Properties)
		y, _ := c.value(b.Properties)
		return x != y
	})
}

// betterElsewhere says, for each criterion on which another member does better
// than the first, which one and by how much: the first won on an earlier
// criterion, and the reader may weigh them otherwise.
func betterElsewhere(files []File, usable []criterion) []string {
	var out []string
	kept := files[0].Properties
	for _, c := range usable {
		top, _ := c.value(kept)
		var better *Properties
		for _, f := range files[1:] {
			if c.comparable != nil && !c.comparable(f.Properties, kept) {
				continue
			}
			if v, _ := c.value(f.Properties); v > top {
				top, better = v, f.Properties
			}
		}
		if better != nil {
			out = append(out, "another member does better on "+c.name+" than the kept one: "+c.text(better, kept))
		}
	}
	return out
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
	props := measureAll(ctx, todo, workers, func(f File) *Properties {
		if m := measurers[f.Media]; m != nil {
			return m(f.Path)
		}
		return nil
	})
	inspectAll(ctx, res.Near, props, workers)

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

// inspectAll decodes the pictures whose pixels alone can tell what the ranking
// needs: those that may be transparent, and those not declared grey, which may
// hold a grey picture all the same. Each decode is bounded by maxInspectPixels.
func inspectAll(ctx context.Context, groups []Group, props map[string]*Properties, workers int) {
	var todo []File
	colour := map[string]bool{} // files whose colour content is asked for
	seen := map[string]bool{}
	for _, g := range groups {
		for _, f := range g.Files {
			p := props[f.Path]
			if p == nil {
				continue
			}
			// An indexed file can carry palettes its header does not show (a GIF
			// frame has its own), so "gray" proves nothing for it.
			if p.Color != "gray" || p.Indexed {
				colour[f.Path] = true
			}
			if !seen[f.Path] && (p.mayBeTransparent || colour[f.Path]) {
				seen[f.Path] = true
				todo = append(todo, f)
			}
		}
	}
	found := measureAll(ctx, todo, workers, func(f File) *Properties {
		var p Properties
		p.Transparency, p.ColorContent, _ = inspectPixels(f.Path) // "" is unknown
		return &p
	})
	for path, q := range found {
		p := props[path]
		if p.mayBeTransparent {
			p.Transparency = q.Transparency
			if q.Transparency == "few" {
				p.Transparency, p.faintTransparency = "none", true
			}
		}
		if colour[path] {
			// Unreadable pixels leave the declared type unproven: unknown. The
			// declared type stays: compression is ranked by it.
			p.ColorContent = q.ColorContent
			p.colorUnread = q.ColorContent == ""
		}
	}
}

// measureAll applies measure to every file, in parallel.
//
// A file that cannot be measured has no properties: it is ranked as unknown,
// not reported as an error, since it is already in its group.
func measureAll(ctx context.Context, files []File, workers int, measure func(File) *Properties) map[string]*Properties {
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
				out <- outcome{f.Path, measure(f)}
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
	"gif":  gifProperties,
}

func gifProperties(r io.Reader, p *Properties) {
	p.Compression, p.BitDepth = "lossless", 8
	frames, transparent, err := gifInfo(r)
	p.framesAtLeast = err != nil
	// A damaged file with two whole frames is still an animation.
	if err != nil && frames < 2 {
		return
	}
	p.Frames, p.mayBeTransparent = frames, transparent
	if !transparent {
		p.Transparency = "none"
	}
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
	_, p.Indexed = cfg.ColorModel.(color.Palette)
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
	// A JPEG holds one picture and has no transparency.
	p.Compression, p.Frames, p.Transparency = "lossy", 1, "none"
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
	// The rest of IHDR (3 bytes) and its CRC.
	if _, err := io.CopyN(io.Discard, r, 7); err != nil {
		return
	}
	frames, chunk, err := pngInfo(r)
	if err != nil {
		return
	}
	p.Frames = frames
	// acTL only declares: count what the file holds.
	if s, ok := r.(io.ReadSeeker); ok && frames > 1 {
		if _, err := s.Seek(pngHeaderSize, io.SeekStart); err == nil {
			if held, all := pngFrameCount(s); all && held < frames {
				p.Frames, p.framesAtLeast = max(held, 1), true
			}
		}
	}
	p.mayBeTransparent = chunk || head[25] == 4 || head[25] == 6
	if !p.mayBeTransparent {
		p.Transparency = "none"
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
	if cfg.Kind == container.Video {
		p.Sound = soundOf(r.File())
	}
	samples, err := r.Samples(id)
	if err != nil {
		return p
	}
	measureSamples(p, cfg, samples)
	return p
}

// soundOf says whether a video has sound. ⛔ go-avkit's MPEG-TS reader lists
// only the elementary streams it can hand over (LATM AAC, DTS or Opus are left
// out, without a trace), so a transport stream that lists no sound is unknown,
// never silent.
func soundOf(f *container.File) string {
	switch {
	case len(f.AudioTracks()) > 0:
		return "yes"
	case f.Format == "mpegts":
		return ""
	}
	return "none"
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
		if ch := int64(cfg.Channels); ch > 0 && int(cfg.Timescale) == cfg.SampleRate && ticks > 0 {
			p.BitDepth = pcmBitDepth(bytes, ticks, ch)
		}
	}
}

// pcmBitDepth is the width of one sample of one channel, from the bytes that
// hold ticks frames of ch channels; 0 when they do not hold a whole number of
// bytes each, or more than a 64-bit sample. ticks and ch are positive and come
// from the file, so their product is bounded before it is taken: it can wrap,
// to zero.
func pcmBitDepth(bytes, ticks, ch int64) int {
	if ticks > math.MaxInt64/ch || bytes%(ticks*ch) != 0 {
		return 0
	}
	if width := bytes / (ticks * ch); width <= 8 {
		return int(8 * width)
	}
	return 0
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
