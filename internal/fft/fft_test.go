package fft

import (
	"math"
	"math/bits"
	"math/cmplx"
	"math/rand/v2"
	"slices"
	"testing"
)

// plain is the transform of version 0.1. The result must stay the same to the
// last bit, because the volume of stored profiles depends on it.
func plain(x []complex128) {
	n := len(x)
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	tw := make([]complex128, n/2)
	for i := range tw {
		tw[i] = cmplx.Exp(complex(0, -2*math.Pi*float64(i)/float64(n)))
	}
	for half := 1; half < n; half *= 2 {
		step := n / (2 * half)
		for s := 0; s < n; s += 2 * half {
			for k := range half {
				a, b := x[s+k], x[s+k+half]*tw[k*step]
				x[s+k], x[s+k+half] = a+b, a-b
			}
		}
	}
}

func noise(n int) []complex128 {
	r := rand.New(rand.NewPCG(1, 2))
	x := make([]complex128, n)
	for i := range x {
		x[i] = complex(r.NormFloat64(), r.NormFloat64())
	}
	return x
}

func TestTransformIsUnchanged(t *testing.T) {
	for n := 1; n <= 1<<20; n *= 2 {
		x := noise(n)
		want := slices.Clone(x)
		if plain(want); n > 1 {
			Transform(x)
		}
		if !slices.Equal(x, want) {
			t.Errorf("%d points differ", n)
		}
	}
}

func TestConvolve(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		a, b := make([]float64, 1+r.IntN(300)), make([]float64, 1+r.IntN(300))
		for i := range a {
			a[i] = r.NormFloat64()
		}
		for i := range b {
			b[i] = r.NormFloat64() * 1e-6
		}
		want := make([]float64, len(a)+len(b)-1)
		for i, v := range a {
			for j, w := range b {
				want[i+j] += v * w
			}
		}
		got := Convolve(a, b)
		if len(got) != len(want) {
			t.Fatal(len(got), len(want))
		}
		for i := range got {
			if math.Abs(got[i]-want[i]) > 1e-17*300 {
				t.Fatalf("sample %d: %g, want %g", i, got[i], want[i])
			}
		}
	}
}

func BenchmarkTransform(b *testing.B) {
	x := noise(1 << 23)
	b.Run("now", func(b *testing.B) {
		for b.Loop() {
			Transform(x)
		}
	})
	b.Run("before", func(b *testing.B) {
		for b.Loop() {
			plain(x)
		}
	})
}
