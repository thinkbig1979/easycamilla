package analysis

import (
	"testing"

	"easycamilla/internal/importer"
)

// The longest FIR of a text file, at 192 kHz.
func BenchmarkLongest(b *testing.B) {
	p := profile(192000, []importer.Filter{impulse(1<<20-1, .5)}, []importer.Filter{impulse(1<<20-1, .5)})
	b.ReportAllocs()
	for b.Loop() {
		Analyse(p)
	}
}
