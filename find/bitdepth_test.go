package find

import (
	"math"
	"testing"
)

func TestPCMBitDepthOnBothSidesOfItsBounds(t *testing.T) {
	cases := []struct {
		name             string
		bytes, ticks, ch int64
		want             int
	}{
		{"16-bit stereo", 8, 2, 2, 16},
		{"not a whole number of bytes per sample", 5, 2, 1, 0},
		{"64-bit", 16, 2, 1, 64},
		{"wider than 64 bits", 18, 2, 1, 0},
		// The product that wraps is TestASampleTableThatWrapsHasNoBitDepth: it
		// would panic here and hide the assertions above.
		{"the largest product that does not wrap", math.MaxInt64, math.MaxInt64, 1, 8},
	}
	for _, c := range cases {
		if got := pcmBitDepth(c.bytes, c.ticks, c.ch); got != c.want {
			t.Errorf("%s: pcmBitDepth(%d, %d, %d) = %d, want %d", c.name, c.bytes, c.ticks, c.ch, got, c.want)
		}
	}
}
