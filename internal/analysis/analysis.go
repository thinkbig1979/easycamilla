// Package analysis derives the safety and loudness figures from the filters.
package analysis

import (
	"math"
	"math/bits"
	"math/cmplx"

	"easycamilla/internal/importer"
)

type Result struct {
	PeakGain     []float64 // highest gain at any frequency, dB, per channel
	Loudness     []float64 // K-weighted gain on a pink spectrum, dB, per channel
	Attenuation  float64   // dB to apply to both paths so no frequency exceeds 0 dB, <= 0
	Trim         float64   // dB for the bypass path to match loudness
	AlignSamples int       // delay for the bypass path
}

func db(power float64) float64 { return 10 * math.Log10(power) }

func Analyse(p *importer.Profile) Result {
	var r Result
	sum, highest := 0.0, math.Inf(-1)
	align := math.MaxInt
	for _, filters := range p.Channels {
		var power []float64 // squared magnitude of the whole chain
		// At least 8 points per tap of the whole chain, so that narrow peaks
		// between two points are not missed.
		size, lag, taps := 1<<17, 0, 0
		for _, f := range filters {
			taps += len(f.Taps)
		}
		for size < 8*taps {
			size *= 2
		}
		power = make([]float64, size/2+1)
		for i := range power {
			power[i] = 1
		}
		for _, f := range filters {
			lag += int(f.Delay)
			if f.Taps == nil {
				continue
			}
			x := make([]complex128, size)
			top := 0
			for i, v := range f.Taps {
				x[i] = complex(v, 0)
				if math.Abs(v) > math.Abs(f.Taps[top]) {
					top = i
				}
			}
			lag += top
			fft(x)
			for i := range power {
				a := cmplx.Abs(x[i])
				power[i] *= a * a
			}
		}
		peak, weighted, total := 0.0, 0.0, 0.0
		for i, v := range power {
			peak = max(peak, v)
			if f := float64(i) * float64(p.Rate) / float64(size); f >= 20 && f <= 20000 {
				w := kWeight(f) / f
				weighted += v * w
				total += w
			}
		}
		r.PeakGain = append(r.PeakGain, db(peak))
		r.Loudness = append(r.Loudness, db(weighted/total))
		sum += weighted / total
		highest = max(highest, db(peak))
		align = min(align, lag)
	}
	r.Trim = db(sum / float64(len(p.Channels)))
	r.Attenuation = min(0, -highest)
	if align > p.Rate/1000 { // shorter than 1 ms is not audible as a jump
		r.AlignSamples = align
	}
	return r
}

// kWeight is the squared magnitude of the ITU-R BS.1770 K-weighting at f Hz,
// from the 48 kHz reference coefficients.
func kWeight(f float64) float64 {
	z := cmplx.Exp(complex(0, -2*math.Pi*f/48000))
	h := func(b0, b1, b2, a1, a2 float64) complex128 {
		c := func(v float64) complex128 { return complex(v, 0) }
		return (c(b0) + c(b1)*z + c(b2)*z*z) / (1 + c(a1)*z + c(a2)*z*z)
	}
	a := cmplx.Abs(h(1.53512485958697, -2.69169618940638, 1.19839281085285, -1.69065929318241, 0.73248077421585) *
		h(1, -2, 1, -1.99004745483398, 0.99007225036621))
	return a * a
}

// fft is an in-place radix-2 transform; len(x) must be a power of two.
func fft(x []complex128) {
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
