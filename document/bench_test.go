package document

import (
	"context"
	"strings"
	"testing"
)

// BenchmarkRead extracts the text of one generated document of 2000 words.
func BenchmarkRead(b *testing.B) {
	lines := prose(1, 2000)
	for _, c := range []struct {
		name string
		data []byte
	}{
		{"docx", docx(b, lines)},
		{"xlsx", xlsx(b, lines)},
		{"pptx", pptx(b, [][]string{lines})},
		{"odt", odf(b, "text", lines)},
		{"pdf", pdf(b, lines, 80, "")},
	} {
		b.Run(c.name, func(b *testing.B) {
			p := write(b, "f", c.data)
			b.SetBytes(int64(len(c.data)))
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := Read(context.Background(), p, DefaultLimits()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkAnalyzeCompare fingerprints 1000 documents of 2000 words, one in ten
// an edited copy of the one before it, and compares them all.
func BenchmarkAnalyzeCompare(b *testing.B) {
	texts := make([]string, 1000)
	for i := range texts {
		texts[i] = strings.Join(prose(uint64(i), 2000), "\n")
		if i%10 == 9 {
			texts[i] = texts[i-1] + "\nand one more sentence."
		}
	}
	docs := make([]Fingerprint, len(texts))
	b.ReportAllocs()
	for b.Loop() {
		for i, t := range texts {
			fp, ok := Analyze(t)
			if !ok {
				b.Fatal("too little text")
			}
			docs[i] = fp
		}
		Compare(docs, Thresholds{Resemblance: 0.8, Containment: 0.9})
	}
}
