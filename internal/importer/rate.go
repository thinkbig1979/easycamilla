package importer

import (
	"fmt"
	"math"
)

// Conversion of filters to another sample rate: a windowed sinc, worked out at
// the exact times of the new samples. It is flat up to passBand of half the
// lowest rate, and silent from half the lowest rate. So going up adds no
// images, and going down no aliases.
const (
	passBand = 0.907 // 20 kHz at 44.1 kHz
	silence  = 120.0 // dB

	maxSeconds = 6       // of a filter at its own rate
	maxMade    = 1 << 20 // samples of a converted filter: 5.5 s at 192 kHz

	minRate, maxRate = 8000, 768000 // Hz
)

// halfWidth is the time in seconds before and after a sample that counts, by
// the formula of Kaiser.
func halfWidth(from, to int) float64 {
	return (silence - 7.95) / 14.36 / ((1 - passBand) * float64(min(from, to)) / 2) / 2
}

// Room is how many samples a converted filter starts later. All sides get the
// same number, so nothing of their start is cut off.
func Room(from, to int) int {
	if from == to {
		return 0
	}
	return int(math.Ceil(halfWidth(from, to)*float64(to))) + 1
}

func bessel(x float64) float64 {
	sum, term := 1.0, 1.0
	for k := 1.0; term > sum*1e-17; k++ {
		term *= x / (2 * k) * x / (2 * k)
		sum += term
	}
	return sum
}

// resample converts a filter, and delays it by Room and by late new samples.
// The gain at each frequency stays the same.
func resample(taps []float64, from, to int, late float64) []float64 {
	half := halfWidth(from, to)
	cut := (1 + passBand) * float64(min(from, to)) / 4 // the middle of the slope
	beta := 0.1102 * (silence - 8.7)
	scale := 2 * cut / float64(to) / bessel(beta)
	kernel := func(t float64) float64 {
		w := t / half
		if w = 1 - w*w; w <= 0 {
			return 0
		}
		v := scale * bessel(beta*math.Sqrt(w))
		if x := 2 * math.Pi * cut * t; x != 0 {
			v *= math.Sin(x) / x
		}
		return v
	}
	// A new sample lies at a whole old sample plus a part. Most pairs of rates
	// have few different parts, which are all in the table. Otherwise the value
	// between two parts is a straight line, which is off by less than -140 dB.
	common := gcd(from, to)
	parts, exact := to/common, true
	if parts > 4096 {
		parts, exact = 4096, false
	}
	shift, rest := math.Modf(late * float64(from) / float64(to))
	side := int(math.Ceil(half*float64(from))) + 2
	table := make([][]float64, parts+1)
	for i := range table {
		table[i] = make([]float64, 2*side+1)
		for j := range table[i] {
			table[i][j] = kernel((float64(i)/float64(parts) - rest - float64(j-side)) / float64(from))
		}
	}
	room := Room(from, to)
	out := make([]float64, int(math.Ceil(float64(len(taps))*float64(to)/float64(from)+late))+2*room)
	for m := range out {
		at := (m - room) * from
		whole := at / to
		if at%to < 0 {
			whole--
		}
		left := at - whole*to
		var row, next []float64
		share := 0.0
		if exact {
			row = table[left/common]
		} else {
			var i float64
			i, share = math.Modf(float64(left) / float64(to) * float64(parts))
			row, next = table[int(i)], table[int(i)+1]
		}
		first := whole - int(shift) - side // the old sample of row[0]
		sum := 0.0
		for j := max(0, -first); j < len(row) && first+j < len(taps); j++ {
			v := row[j]
			if share != 0 {
				v += share * (next[j] - v)
			}
			sum += v * taps[first+j]
		}
		out[m] = sum
	}
	return out
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// Convert makes the filters of a profile for another sample rate. Everything a
// side does becomes one FIR, and a delay of whole samples. The rest of a delay
// goes into the FIR, so the time between the sides stays exact.
func Convert(p *Profile, rate int) (*Profile, error) {
	if rate == p.Rate {
		return p, nil
	}
	if min(rate, p.Rate) < minRate || max(rate, p.Rate) > maxRate {
		return nil, fmt.Errorf("filters cannot be converted from %d to %d Hz", p.Rate, rate)
	}
	if len(p.Channels) != 2 {
		return nil, fmt.Errorf("only stereo is supported, %s has %d channels", p.Name, len(p.Channels))
	}
	var sides [2]side
	for ch, chain := range p.Channels {
		taps, late := []float64{1}, 0.0
		for _, f := range chain {
			if late += f.Delay; f.Taps == nil {
				continue
			}
			if taps = convolve(taps, f.Taps); len(taps) > maxSeconds*p.Rate {
				return nil, fmt.Errorf("the filters are too long to convert, the limit is %d seconds", maxSeconds)
			}
		}
		whole, rest := math.Modf(late * float64(rate) / float64(p.Rate))
		var err error
		if sides[ch].taps, err = converted(taps, p.Rate, rate, rest); err != nil {
			return nil, err
		}
		if sides[ch].delay = int(whole); whole > maxDelaySamples {
			return nil, tooLate(whole, rate)
		}
	}
	q := made(rate, sides)
	q.Name, q.File, q.Warnings = p.Name, p.File, p.Warnings
	return q, nil
}

func tooLate(delay float64, rate int) error {
	return fmt.Errorf("the delay is %.0f samples at a sample rate of %g kHz, and the limit is %d", delay, float64(rate)/1000, maxDelaySamples)
}

func converted(taps []float64, from, to int, late float64) ([]float64, error) {
	taps = cut(resample(cut(taps, leftOut), from, to, late), leftOut)
	if len(taps) > maxMade {
		return nil, fmt.Errorf("the filters are too long for a sample rate of %g kHz", float64(to)/1000)
	}
	return taps, nil
}
