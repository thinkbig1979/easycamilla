package importer

import (
	"errors"
	"fmt"
	"math"

	"easycamilla/internal/fft"
)

// eqFilter is one filter of a text file, as the file gives it. The formulas are
// those of the Audio EQ Cookbook by Robert Bristow-Johnson.
type eqFilter struct {
	place
	kind   eqKind
	fc     float64 // Hz
	gain   float64 // dB
	q      float64 // zero: use bw or slope
	bw     float64 // octaves
	slope  float64 // of a shelf, 1 is 12 dB per octave
	corner bool    // fc of a shelf is its corner instead of its centre
	dot    string  // fc in the file, if its dot was read as a thousands mark
}

type eqKind int

const (
	peaking eqKind = iota
	lowPass
	highPass
	bandPass
	notch
	allPass
	lowShelf
	highShelf
)

type biquad struct{ b0, b1, b2, a1, a2 float64 }

func (f eqFilter) shelf() bool { return f.kind == lowShelf || f.kind == highShelf }

// flat filters do nothing at any frequency.
func (f eqFilter) flat() bool { return f.gain == 0 && (f.kind == peaking || f.shelf()) }

// biquad calculates the filter for a sample rate.
func (f eqFilter) biquad(rate float64) (biquad, error) {
	a := math.Pow(10, f.gain/40)
	fc := f.fc
	if f.shelf() && f.corner {
		s := f.slope
		if f.q > 0 { // the slope that belongs to this Q
			s = 1 / ((1/(f.q*f.q)-2)/(a+1/a) + 1)
		}
		move := math.Pow(10, math.Abs(f.gain)/80/s)
		if f.kind == highShelf {
			move = 1 / move
		}
		fc *= move
	}
	if !(fc > 0 && fc < rate/2) {
		if fc != f.fc {
			return biquad{}, fmt.Errorf("the centre of this shelf is at %.0f Hz. That does not fit in a sample rate of %g kHz", fc, rate/1000)
		}
		return biquad{}, fmt.Errorf("Fc is %g Hz. At a sample rate of %g kHz it must be below %g Hz", fc, rate/1000, rate/2)
	}
	sin, cos := math.Sincos(2 * math.Pi * fc / rate)
	var alpha float64
	switch {
	case f.q > 0:
		alpha = sin / (2 * f.q)
	case f.bw > 0:
		alpha = sin * math.Sinh(math.Ln2/2*f.bw*(2*math.Pi*fc/rate)/sin)
	default:
		x := (a+1/a)*(1/f.slope-1) + 2
		if !(x > 0) {
			return biquad{}, fmt.Errorf("a slope of %g dB is too steep for a gain of %g dB", 12*f.slope, f.gain)
		}
		alpha = sin / 2 * math.Sqrt(x)
	}
	var b biquad
	var a0 float64
	switch f.kind {
	case peaking:
		b, a0 = biquad{1 + alpha*a, -2 * cos, 1 - alpha*a, -2 * cos, 1 - alpha/a}, 1+alpha/a
	case lowPass:
		b, a0 = biquad{(1 - cos) / 2, 1 - cos, (1 - cos) / 2, -2 * cos, 1 - alpha}, 1+alpha
	case highPass:
		b, a0 = biquad{(1 + cos) / 2, -1 - cos, (1 + cos) / 2, -2 * cos, 1 - alpha}, 1+alpha
	case bandPass: // 0 dB at the centre
		b, a0 = biquad{alpha, 0, -alpha, -2 * cos, 1 - alpha}, 1+alpha
	case notch:
		b, a0 = biquad{1, -2 * cos, 1, -2 * cos, 1 - alpha}, 1+alpha
	case allPass:
		b, a0 = biquad{1 - alpha, -2 * cos, 1 + alpha, -2 * cos, 1 - alpha}, 1+alpha
	default:
		// The high shelf is the low one with the spectrum turned around.
		turn := 1.0
		if f.kind == highShelf {
			turn, cos = -1, -cos
		}
		r := 2 * math.Sqrt(a) * alpha
		b = biquad{a * ((a + 1) - (a-1)*cos + r), turn * 2 * a * ((a - 1) - (a+1)*cos), a * ((a + 1) - (a-1)*cos - r), turn * -2 * ((a - 1) + (a+1)*cos), (a + 1) + (a-1)*cos - r}
		a0 = (a + 1) + (a-1)*cos + r
	}
	b = biquad{b.b0 / a0, b.b1 / a0, b.b2 / a0, b.a1 / a0, b.a2 / a0}
	// Stable, also after rounding. This also catches what is not a number.
	if !(math.Abs(b.a2) < 1 && math.Abs(b.a1) < 1+b.a2) || math.IsInf(b.b0+b.b1+b.b2, 0) || math.IsNaN(b.b0+b.b1+b.b2) {
		return biquad{}, errTooNarrow
	}
	return b, nil
}

var errTooNarrow = errors.New("this filter is too narrow at too low a frequency")

// decay is the number of samples after which the filter is that much softer.
func (b biquad) decay(by float64) float64 {
	radius := math.Sqrt(max(b.a2, 0))
	if d := b.a1*b.a1/4 - b.a2; d > 0 {
		radius = math.Abs(b.a1)/2 + math.Sqrt(d)
	}
	return math.Log(by) / math.Log(radius)
}

// run filters in place, in 64 bits.
func (b biquad) run(x []float64) {
	var s1, s2 float64
	for i, v := range x {
		y := b.b0*v + s1
		s1 = b.b1*v - b.a1*y + s2
		s2 = b.b2*v - b.a2*y
		if math.Abs(s1)+math.Abs(s2) < 1e-200 { // such small numbers are slow
			s1, s2 = 0, 0
		}
		x[i] = y
	}
}

// What an FIR leaves out of a filter that never ends. The sum of the samples
// bounds the error at every frequency, so that is at least 100 dB below the
// peak, with a margin for what is combined with it.
const leftOut = 3e-6

// longest is the limit for the length of an FIR: about 5.5 s at each rate.
func longest(rate int) int {
	n := 1 << 18
	for r := 50000; r < rate && n < 1<<20; r *= 2 {
		n *= 2
	}
	return n
}

// fir combines filters to one FIR, just long enough.
func fir(filters []eqFilter, rate int) ([]float64, error) {
	var chain []biquad
	limit := longest(rate)
	n := 1 << 10
	slowest, at := 0.0, place{}
	for _, f := range filters {
		if f.flat() {
			continue
		}
		b, err := f.biquad(float64(rate))
		if err != nil {
			return nil, lineError(f.place, "%w", err)
		}
		if d := b.decay(leftOut); d > slowest {
			slowest, at = d, f.place
		}
		chain = append(chain, b)
	}
	if len(chain) == 0 {
		return []float64{1}, nil
	}
	for float64(n) < slowest {
		n *= 2
	}
	for ; n <= limit; n *= 2 {
		x := make([]float64, 2*n) // the second half shows that the first is long enough
		x[0] = 1
		top, sum := 1.0, 1.0
		for _, b := range chain {
			b.run(x)
			sum = 0
			for _, v := range x {
				sum += math.Abs(v)
			}
			top = max(top, sum)
		}
		// 64 bits have 16 digits. This leaves 7 of them.
		if !(top <= 1e9*sum) {
			return nil, errors.New("these filters raise and lower the sound by too much to calculate it exactly")
		}
		if x = cut(x, leftOut); len(x) <= n {
			return x, nil
		}
	}
	return nil, lineError(at, "%w", errTooNarrow)
}

// cut takes the end off that adds less than this part of the whole.
func cut(x []float64, part float64) []float64 {
	energy := 0.0
	for _, v := range x {
		energy += v * v
	}
	allowed, sum := part*math.Sqrt(energy), 0.0
	for i := len(x) - 1; i > 0; i-- {
		if sum += math.Abs(x[i]); sum > allowed {
			return x[:i+1]
		}
	}
	return x[:1]
}

// gain in dB as a factor.
func factor(db float64) float64 { return math.Pow(10, db/20) }

func convolve(a, b []float64) []float64 {
	if len(a) == 1 || len(b) == 1 {
		if len(a) == 1 {
			a, b = b, a
		}
		out := make([]float64, len(a))
		for i, v := range a {
			out[i] = v * b[0]
		}
		return out
	}
	return fft.Convolve(a, b)
}
