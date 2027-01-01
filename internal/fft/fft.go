// Package fft has the Fourier transform that the filters and their analysis use.
package fft

import (
	"math"
	"math/bits"
	"math/cmplx"
	"slices"
	"sync"
)

// Transform is an in-place radix-2 transform; len(x) must be a power of two.
func Transform(x []complex128) {
	n := len(x)
	if n < 2 {
		return
	}
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	// The factors of each step in a row of their own: tw[half:2*half].
	tw := make([]complex128, n)
	parallel(n/2, func(from, to int) {
		for i := from; i < to; i++ {
			tw[n/2+i] = cmplx.Exp(complex(0, -2*math.Pi*float64(i)/float64(n)))
		}
	})
	for i := n/2 - 1; i > 0; i-- {
		tw[i] = tw[2*i]
	}
	steps(x, tw)
}

// steps does all steps of a part before the next part, so that the part stays
// in the cache. Large halves run side by side.
func steps(x, tw []complex128) {
	half := len(x) / 2
	if half >= 1<<16 {
		var w sync.WaitGroup
		w.Go(func() { steps(x[:half], tw) })
		steps(x[half:], tw)
		w.Wait()
	} else if half > 1 {
		steps(x[:half], tw)
		steps(x[half:], tw)
	}
	if half < 1<<18 {
		join(x, tw, 0, half)
		return
	}
	parallel(half, func(from, to int) { join(x, tw, from, to) })
}

func join(x, tw []complex128, from, to int) {
	half := len(x) / 2
	low, high, f := x[:half], x[half:2*half], tw[half:2*half]
	for k := from; k < to; k++ {
		a, b := low[k], high[k]*f[k]
		low[k], high[k] = a+b, a-b
	}
}

// parallel divides n items over at most four parts, if that is worth it.
func parallel(n int, f func(from, to int)) {
	if n < 1<<18 {
		f(0, n)
		return
	}
	var w sync.WaitGroup
	for i := range 4 {
		w.Go(func() { f(i*n/4, (i+1)*n/4) })
	}
	w.Wait()
}

// Inverse undoes Transform.
func Inverse(x []complex128) {
	Transform(x)
	slices.Reverse(x[1:])
	n := complex(1/float64(len(x)), 0)
	for i := range x {
		x[i] *= n
	}
}

// Convolve returns len(a)+len(b)-1 samples.
func Convolve(a, b []float64) []float64 {
	n := len(a) + len(b) - 1
	size := 1
	for size < n {
		size *= 2
	}
	x := make([]complex128, size)
	// Both in one transform, as the real and the imaginary part: (a+ib)^2 has
	// 2ab as its imaginary part.
	top := func(v []float64) (m float64) {
		for _, s := range v {
			m = max(m, math.Abs(s))
		}
		return m
	}
	scale := 1.0 // of b, so that the smaller one keeps its precision
	if t := top(b); t > 0 && top(a) > 0 {
		scale = top(a) / t
	}
	for i, v := range a {
		x[i] = complex(v, 0)
	}
	for i, v := range b {
		x[i] += complex(0, v*scale)
	}
	Transform(x)
	for i := range x {
		x[i] *= x[i]
	}
	Inverse(x)
	out := make([]float64, n)
	for i := range out {
		out[i] = imag(x[i]) / 2 / scale
	}
	return out
}
