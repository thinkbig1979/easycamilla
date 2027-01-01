package importer

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"slices"
	"strings"

	"easycamilla/internal/fft"
)

// curve is a GraphicEQ line: gains at frequencies, with straight lines between
// them on a logarithmic frequency scale, and flat outside them.
type curve struct {
	place
	points []point // by frequency
}

type point struct{ f, gain float64 }

// lowest gain of a curve in dB. Below it, silence is silence.
const lowest = -100

func parseCurve(value string) (c curve, err error) {
	for _, part := range strings.Split(value, ";") {
		w := strings.Fields(part)
		if len(w) == 0 {
			continue
		}
		if len(w) != 2 {
			return c, fmt.Errorf("%q is not a frequency and a gain. Expected, for example: GraphicEQ: 20 -1.5; 1000 0", clean(part))
		}
		if len(c.points) == maxPoints {
			return c, fmt.Errorf("there are more than %d points", maxPoints)
		}
		// Here a dot is always the decimal mark: 26.303 is not 26303 Hz.
		p := point{}
		if p.f, err = number(w[0]); err != nil {
			return c, err
		} else if p.f <= 0 {
			return c, fmt.Errorf("a frequency must be more than 0 Hz, not %s", clean(w[0]))
		}
		if p.gain, err = number(w[1]); err != nil {
			return c, err
		} else if p.gain > maxDB {
			return c, fmt.Errorf("%g dB is too much for a correction", p.gain)
		}
		p.gain = max(p.gain, lowest)
		c.points = append(c.points, p)
	}
	if len(c.points) == 0 {
		return c, errors.New("the curve has no points")
	}
	slices.SortStableFunc(c.points, func(a, b point) int { return cmp.Compare(a.f, b.f) })
	c.points = slices.Compact(c.points)
	for i := range c.points[1:] {
		if c.points[i].f == c.points[i+1].f {
			return c, fmt.Errorf("%g Hz is given twice, with other gains", c.points[i].f)
		}
	}
	return c, nil
}

// addTo adds the gains in dB at these frequencies, which must go up.
func (c curve) addTo(gains []float64, step float64) {
	p, i := c.points, 0
	for k := range gains {
		f := float64(k) * step
		for i < len(p) && p[i].f <= f {
			i++
		}
		gains[k] += c.between(i, f)
	}
}

// between is the gain at f, which lies below point i and not below the one before it.
func (c curve) between(i int, f float64) float64 {
	p := c.points
	if i == 0 {
		return p[0].gain
	} else if i == len(p) {
		return p[i-1].gain
	}
	a, b := p[i-1], p[i]
	return a.gain + (b.gain-a.gain)*math.Log(f/a.f)/math.Log(b.f/a.f)
}

// How close an FIR must follow its curves. A curve has corners, and no FIR
// follows those exactly. Nobody hears 0.1 dB.
const (
	closeEnough = 0.1 // dB
	tooFar      = 1   // dB, with the longest FIR
)

// curveFIR makes one minimum-phase FIR of all curves of a side. It is the
// shortest of a few lengths that follows them closely enough.
func curveFIR(curves []curve, rate int) ([]float64, error) {
	flat := 0.0
	for _, c := range curves {
		if len(c.points) > 1 {
			flat = math.NaN()
		}
		flat += c.points[0].gain
	}
	if !math.IsNaN(flat) {
		return []float64{factor(flat)}, nil
	}
	off := 0.0
	for n := longest(rate) / 8; n <= longest(rate); n *= 2 {
		size := 4 * n // of the transform, so that its end does not fold back
		step := float64(rate) / float64(size)
		gains := make([]float64, size/2+1)
		for _, c := range curves {
			c.addTo(gains, step)
		}
		if slices.Max(gains) > maxDB {
			return nil, lineError(curves[0].place, "the curves are too loud to be a correction")
		}
		taps := minimumPhase(gains)[:n]
		// Cutting it off gives ripple. Fading the second half does not.
		for i := n / 2; i < n; i++ {
			taps[i] *= 0.5 + 0.5*math.Cos(math.Pi*float64(i-n/2)/float64(n/2))
		}
		if off = deviation(taps, gains, step); off <= closeEnough {
			return cut(taps, leftOut), nil
		} else if n == longest(rate) && off <= tooFar {
			return taps, nil
		}
	}
	return nil, lineError(curves[0].place, "this curve is too steep: the filter would be %.0f dB off", math.Ceil(off))
}

// minimumPhase makes a filter with these gains in dB, from 0 Hz to half the
// sample rate, and the shortest delay. The phase follows from the cepstrum:
// its second half is folded onto the first.
func minimumPhase(gains []float64) []float64 {
	half := len(gains) - 1
	x := make([]complex128, 2*half)
	for i, g := range gains {
		v := complex(g*math.Ln10/20, 0)
		x[i], x[(2*half-i)%(2*half)] = v, v
	}
	fft.Inverse(x)
	for i := 1; i < half; i++ {
		x[i] = complex(2*real(x[i]), 0)
		x[half+i] = 0
	}
	x[0], x[half] = complex(real(x[0]), 0), complex(real(x[half]), 0)
	fft.Transform(x)
	for i, v := range x {
		x[i] = cmplx.Exp(v)
	}
	fft.Inverse(x)
	taps := make([]float64, len(x))
	for i, v := range x {
		taps[i] = real(v)
	}
	return taps
}

// deviation is the largest difference in dB between a filter and its gains,
// where people can hear it: 10 Hz to 20 kHz, and not below -60 dB of the peak.
func deviation(taps, gains []float64, step float64) (worst float64) {
	x := make([]complex128, 2*(len(gains)-1))
	for i, v := range taps {
		x[i] = complex(v, 0)
	}
	fft.Transform(x)
	top := slices.Max(gains)
	for i, g := range gains {
		if f := float64(i) * step; f >= 10 && f <= 20000 && g > top-60 {
			worst = max(worst, math.Abs(20*math.Log10(cmplx.Abs(x[i]))-g))
		}
	}
	return worst
}
