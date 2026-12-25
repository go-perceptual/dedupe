// What a picture holds that a smaller or flatter copy of it loses: its frames,
// its transparency and its colour.

package find

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
)

const (
	// maxPNGChunks bounds the walk to the first picture data of a PNG.
	maxPNGChunks = 4096
	// maxAnimationChunks bounds the count of an animated PNG's frames, whose
	// data may be cut in many chunks. Past it the declared number stands.
	maxAnimationChunks = 1 << 16
	// pngHeaderSize is the signature and the IHDR chunk.
	pngHeaderSize = 8 + 25
	// maxGIFFrames bounds the count of a GIF's frames.
	maxGIFFrames = 1 << 20
	// colorSpread is how far apart, out of 0xffff, the three channels of a
	// pixel may be and still be grey: 10 levels of 8 bits, for the noise a
	// colour encoding adds to a grey picture.
	colorSpread = 10 * 0x101
	// colorShare: a picture is in colour when more than one pixel in this many
	// is not grey.
	colorShare = 10000
)

// maxInspectPixels bounds the pictures decoded to look at their pixels.
var maxInspectPixels = 1 << 27

var (
	errBadGIF = errors.New("not a readable GIF")
	errBadPNG = errors.New("not a readable PNG")

	errPictureSize = errors.New("no size, or too large to inspect")
)

// gifInfo counts the frames of a GIF without decoding any, and says whether the
// first one has a transparent colour.
func gifInfo(r io.Reader) (frames int, transparent bool, err error) {
	b := bufio.NewReader(r)
	var head [13]byte // signature, screen width and height, flags, background, aspect
	if _, err := io.ReadFull(b, head[:]); err != nil || string(head[:3]) != "GIF" {
		return 0, false, errBadGIF
	}
	skip := func(n int) error {
		_, err := b.Discard(n)
		return err
	}
	// A colour table follows when the high bit of the flags is set.
	table := func(flags byte) error {
		if flags&0x80 == 0 {
			return nil
		}
		return skip(3 << (flags&7 + 1))
	}
	// Data travels in sub-blocks, each led by its length; a zero length ends it.
	blocks := func() error {
		for {
			n, err := b.ReadByte()
			if err != nil || n == 0 {
				return err
			}
			if err := skip(int(n)); err != nil {
				return err
			}
		}
	}
	if err := table(head[10]); err != nil {
		return 0, false, errBadGIF
	}
	for frames < maxGIFFrames {
		kind, err := b.ReadByte()
		if err != nil {
			return frames, transparent, fmt.Errorf("%w: %w", errBadGIF, err)
		}
		switch kind {
		case 0x3b: // trailer
			return frames, transparent, nil
		case 0x21: // extension
			label, err := b.ReadByte()
			if err != nil {
				return frames, transparent, errBadGIF
			}
			// A graphic control extension: its flags precede the frame.
			if label == 0xf9 && frames == 0 {
				control, err := b.Peek(2)
				if err != nil {
					return frames, transparent, errBadGIF
				}
				transparent = control[0] > 0 && control[1]&1 != 0
			}
			if err := blocks(); err != nil {
				return frames, transparent, errBadGIF
			}
		case 0x2c: // image descriptor
			var d [9]byte
			if _, err := io.ReadFull(b, d[:]); err != nil {
				return frames, transparent, errBadGIF
			}
			if table(d[8]) != nil || skip(1) != nil || blocks() != nil {
				return frames, transparent, errBadGIF
			}
			frames++
		default:
			return frames, transparent, errBadGIF
		}
	}
	return frames, transparent, nil
}

// pngInfo reads the chunks of a PNG up to its picture data: the number of
// frames (more than one is an animated PNG) and whether a transparency chunk is
// there. r is just after the IHDR chunk.
func pngInfo(r io.Reader) (frames int, transparency bool, err error) {
	b := bufio.NewReader(r)
	for range maxPNGChunks {
		var head [8]byte // length, type
		if _, err := io.ReadFull(b, head[:]); err != nil {
			break
		}
		length := binary.BigEndian.Uint32(head[:4])
		if length > 1<<31-1-4 {
			break
		}
		rest := int(length) + 4 // and the CRC
		switch string(head[4:]) {
		case "IDAT":
			return max(frames, 1), transparency, nil
		case "tRNS":
			transparency = true
		case "acTL":
			var n [4]byte
			if length < 4 {
				return 0, false, errBadPNG
			}
			if _, err := io.ReadFull(b, n[:]); err != nil {
				return 0, false, fmt.Errorf("%w: %w", errBadPNG, err)
			}
			frames = int(binary.BigEndian.Uint32(n[:]) & (1<<31 - 1))
			rest -= 4
		}
		if _, err := b.Discard(rest); err != nil {
			break
		}
	}
	return 0, false, errBadPNG
}

// pngFrameCount counts the frames of an animated PNG that have their control
// chunk and a whole chunk of data. r is after IHDR. all is false when the walk
// stopped at its bound, the count then being of no use.
func pngFrameCount(r io.Reader) (frames int, all bool) {
	b := bufio.NewReader(r)
	control := false
	for range maxAnimationChunks {
		var head [8]byte
		if _, err := io.ReadFull(b, head[:]); err != nil {
			return frames, true
		}
		length := binary.BigEndian.Uint32(head[:4])
		if length > 1<<31-1-4 {
			return frames, true
		}
		if _, err := b.Discard(int(length) + 4); err != nil {
			return frames, true
		}
		switch string(head[4:]) {
		case "fcTL":
			control = true
		case "IDAT", "fdAT":
			if control {
				frames++
				control = false
			}
		}
	}
	return frames, false
}

// inspectPixels decodes a picture (the first frame of an animation) and says
// whether any pixel is not opaque and whether it shows colour. "" is unknown,
// and err says why.
func inspectPixels(path string) (transparency, content string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	img, err := decodeBounded(file)
	if err != nil {
		return "", "", err
	}
	transparency, content = pixelsOf(img)
	return transparency, content, nil
}

// decodeBounded decodes a picture of at most maxInspectPixels, which its header
// is asked about first.
func decodeBounded(r io.ReadSeeker) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Height <= 0 || cfg.Width > maxInspectPixels/cfg.Height {
		return nil, cmp.Or(err, errPictureSize)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(r)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func pixelsOf(img image.Image) (transparency, content string) {
	m, ok := img.(image.RGBA64Image)
	if !ok {
		return "", ""
	}
	bounds := m.Bounds()
	transparency, content = "none", "gray"
	coloured, seeThrough, limit := 0, 0, bounds.Dx()*bounds.Dy()/colorShare
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := m.RGBA64At(x, y)
			if c.A < 0xffff-colorSpread {
				seeThrough++
			}
			if max(c.R, c.G, c.B)-min(c.R, c.G, c.B) > colorSpread {
				coloured++
			}
		}
	}
	switch {
	case seeThrough > limit:
		transparency = "used"
	case seeThrough > 0:
		transparency = "few"
	}
	if coloured > limit {
		content = "color"
	}
	return transparency, content
}
