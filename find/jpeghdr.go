package find

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
)

// Bounds on the walk through a JPEG's header. The file is untrusted: a real
// photograph has a few dozen marker segments before its first scan.
const (
	maxJPEGSegments = 1024
	maxJPEGFill     = 1 << 16
)

var errJPEGHeader = errors.New("unreadable JPEG header")

// jpegInfo is what the marker segments before the first scan say about how
// the picture was quantised.
type jpegInfo struct {
	precision int        // bits per sample, from SOF
	table     [64]uint16 // the first component's quantisation table, zig-zag order
}

// quantSum is the sum of the quantiser steps: a SMALLER sum is a finer
// quantisation.
func (j jpegInfo) quantSum() int {
	n := 0
	for _, v := range j.table {
		n += int(v)
	}
	return n
}

// ijgQuality returns the quality, 1 to 100, whose scaling of the JPEG
// standard's example luminance table is exactly this table, or 0 when none is.
// It is how libjpeg and image/jpeg build theirs; an encoder with tables of its
// own gets 0 rather than a nearest guess.
func (j jpegInfo) ijgQuality() int {
	for q := 100; q >= 1; q-- {
		scale := 200 - q*2
		if q < 50 {
			scale = 5000 / q
		}
		match := true
		for i, base := range stdLuminance {
			v := min(max((int(base)*scale+50)/100, 1), 255)
			if int(j.table[i]) != v {
				match = false
				break
			}
		}
		if match {
			return q
		}
	}
	return 0
}

// stdLuminance is the example luminance table of the JPEG standard (ITU-T
// T.81 Annex K) in zig-zag order, as image/jpeg's writer holds it.
var stdLuminance = [64]uint8{
	16, 11, 12, 14, 12, 10, 16, 14,
	13, 14, 18, 17, 16, 19, 24, 40,
	26, 24, 22, 22, 24, 49, 35, 37,
	29, 40, 58, 51, 61, 60, 57, 51,
	56, 55, 64, 72, 92, 78, 64, 68,
	87, 69, 55, 56, 80, 109, 81, 87,
	95, 98, 103, 104, 103, 62, 77, 113,
	121, 112, 100, 120, 92, 101, 103, 99,
}

// readJPEGInfo walks the marker segments up to the first scan and returns the
// sample precision and the quantisation table of the first component. It
// decodes no image data.
func readJPEGInfo(r io.Reader) (jpegInfo, error) {
	br := bufio.NewReader(r)
	var soi [2]byte
	if _, err := io.ReadFull(br, soi[:]); err != nil || soi != [2]byte{0xff, 0xd8} {
		return jpegInfo{}, errJPEGHeader
	}

	var (
		tables [4][64]uint16
		have   [4]bool
		info   jpegInfo
		tq     = -1
		fill   int
	)
	for range maxJPEGSegments {
		b, err := br.ReadByte()
		if err != nil || b != 0xff {
			return jpegInfo{}, errJPEGHeader
		}
		marker := byte(0xff)
		for marker == 0xff {
			if marker, err = br.ReadByte(); err != nil || fill > maxJPEGFill {
				return jpegInfo{}, errJPEGHeader
			}
			fill++
		}
		switch {
		case marker == 0xda || marker == 0xd9: // SOS, EOI: the header is over
			if tq < 0 || !have[tq] {
				return jpegInfo{}, errJPEGHeader
			}
			info.table = tables[tq]
			return info, nil
		case marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8):
			continue // no length
		}
		var l [2]byte
		if _, err := io.ReadFull(br, l[:]); err != nil {
			return jpegInfo{}, errJPEGHeader
		}
		n := int(binary.BigEndian.Uint16(l[:])) - 2
		if n < 0 {
			return jpegInfo{}, errJPEGHeader
		}
		isSOF := marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc
		if marker != 0xdb && !isSOF {
			if _, err := br.Discard(n); err != nil {
				return jpegInfo{}, errJPEGHeader
			}
			continue
		}
		seg := make([]byte, n) // at most 65533 bytes
		if _, err := io.ReadFull(br, seg); err != nil {
			return jpegInfo{}, errJPEGHeader
		}
		if isSOF {
			// precision, height, width, count, then (id, sampling, table).
			if len(seg) < 9 || seg[8] > 3 {
				return jpegInfo{}, errJPEGHeader
			}
			info.precision, tq = int(seg[0]), int(seg[8])
			continue
		}
		for len(seg) > 0 {
			pq, id := seg[0]>>4, seg[0]&0x0f
			size := 64 * (int(pq) + 1)
			if pq > 1 || id > 3 || len(seg) < 1+size {
				return jpegInfo{}, errJPEGHeader
			}
			for i := range 64 {
				if pq == 0 {
					tables[id][i] = uint16(seg[1+i])
				} else {
					tables[id][i] = binary.BigEndian.Uint16(seg[1+2*i:])
				}
			}
			have[id] = true
			seg = seg[1+size:]
		}
	}
	return jpegInfo{}, errJPEGHeader
}
