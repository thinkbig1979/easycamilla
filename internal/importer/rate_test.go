package importer

import (
	"encoding/json"
	"fmt"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
)

// sided is a profile with one FIR per side, and delays in samples.
func sided(rate int, left, right []float64, dl, dr int) *Profile {
	return made(rate, [2]side{{taps: left, delay: dl}, {taps: right, delay: dr}})
}

// total is the response of a whole side.
func total(p *Profile, ch int, f float64) complex128 {
	h := complex(1, 0)
	for _, x := range p.Channels[ch] {
		if x.Taps != nil {
			h *= response(x.Taps, f, float64(p.Rate))
		} else {
			h *= cmplx.Exp(complex(0, -2*math.Pi*f*x.Delay/float64(p.Rate)))
		}
	}
	return h
}

// The values come from scipy, see testdata/golden_rate.py.
func TestConversionAgainstScipy(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden_rate.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name       string
		From, To   int
		Taps, Freq []float64
		Re, Im     []float64
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) != 21 {
		t.Fatal(len(cases), err)
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/%d-%d", c.Name, c.From, c.To), func(t *testing.T) {
			t.Parallel()
			q, err := Convert(sided(c.From, c.Taps, c.Taps, 0, 0), c.To)
			if err != nil {
				t.Fatal(err)
			}
			if q.Rate != c.To || len(q.Channels[0]) != 1 {
				t.Fatalf("%d Hz, %d filters", q.Rate, len(q.Channels[0]))
			}
			room := float64(Room(c.From, c.To)) / float64(c.To)
			worst := 0.
			for i, f := range c.Freq {
				want := complex(c.Re[i], c.Im[i]) * cmplx.Exp(complex(0, -2*math.Pi*f*room))
				worst = max(worst, cmplx.Abs(total(q, 0, f)/want-1))
			}
			t.Logf("%-14s %6d to %6d Hz: %.5f dB, room %.2f ms", c.Name, c.From, c.To, dB(1+worst), room*1000)
			if dB(1+worst) > .01 { // also bounds the phase
				t.Errorf("%.4f dB off", dB(1+worst))
			}
			// No images and no aliases: silent from half the lowest rate.
			low := float64(min(c.From, c.To)) / 2
			for f := low; f < float64(c.To)/2; f += 997 {
				if got := dB(cmplx.Abs(total(q, 0, f))); got > -110 {
					t.Errorf("%.0f dB at %.0f Hz", got, f)
				}
			}
		})
	}
}

// The sides keep their own content, and the time between them to a fraction of
// a sample.
func TestConversionKeepsTheSides(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	r := rand.New(rand.NewPCG(seed, 2))
	rates := []int{8000, 32000, 44100, 48000, 88200, 96000, 192000, 44056}
	for range 30 {
		a, b := rates[r.IntN(len(rates))], rates[r.IntN(len(rates))]
		taps := func() []float64 {
			x := make([]float64, 1+r.IntN(400))
			for i := range x {
				x[i] = r.NormFloat64() * math.Exp(-float64(i)/50)
			}
			return x
		}
		p := sided(a, taps(), taps(), r.IntN(300), r.IntN(300))
		// As Cavern can write it: a side with two FIRs, or with none.
		switch r.IntN(4) {
		case 0:
			p.Channels[0] = append(p.Channels[0], Filter{Name: "more", Path: "m", Taps: taps()})
		case 1:
			p.Channels[1] = nil
		}
		q, err := Convert(p, b)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		room := 0.
		if a != b {
			room = float64(Room(a, b)) / float64(b)
		}
		for ch := range 2 {
			top, worst := 0., 0.
			for i := range 20 {
				f := 10 * math.Pow(.9*float64(min(a, b))/2/10, float64(i)/19)
				want := total(p, ch, f) * cmplx.Exp(complex(0, -2*math.Pi*f*room))
				top, worst = max(top, cmplx.Abs(want)), max(worst, cmplx.Abs(total(q, ch, f)-want))
			}
			if dB(worst/top) > -80 { // 0.001 dB
				t.Errorf("seed %d, %d to %d Hz, side %d: %.0f dB off", seed, a, b, ch, dB(worst/top))
			}
			for _, x := range q.Channels[ch] {
				if x.Taps == nil && x.Delay != math.Trunc(x.Delay) {
					t.Errorf("a delay of %v samples", x.Delay)
				}
			}
		}
	}
}

func TestConversionOfTheSameRateChangesNothing(t *testing.T) {
	p := sided(48000, []float64{1. / 3}, []float64{.5}, 0, 3)
	if q, err := Convert(p, 48000); err != nil || q != p {
		t.Error(q, err)
	}
}

// Limits are in time, and the result is bounded.
func TestConversionIsBounded(t *testing.T) {
	long := func(rate int, seconds float64, decay float64) []float64 {
		x := make([]float64, int(seconds*float64(rate)))
		for i := range x {
			x[i] = math.Exp(-float64(i) / float64(rate) / decay)
		}
		return x
	}
	x := long(44100, 5.5, 10) // does not become silent
	if q, err := Convert(sided(44100, x, x, 0, 0), 48000); err != nil || len(q.Channels[0][0].Taps) < 5*48000 {
		t.Error("5.5 s at 44.1 kHz does not fit at 48 kHz", err)
	}
	start := time.Now()
	if _, err := Convert(sided(8000, long(8000, 6, 10), long(8000, 6, 10), 0, 0), 768000); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("6 s at 768 kHz: %v", err)
	}
	if q, err := Convert(sided(8000, long(8000, 6, .05), []float64{1}, 0, 0), 768000); err != nil || len(q.Channels[0][0].Taps) > maxMade {
		t.Errorf("with a silent end: %v", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("took %v", d)
	}
	if _, err := Convert(sided(48000, []float64{1}, []float64{1}, 0, 0), 5); err == nil {
		t.Error("accepts 5 Hz")
	}
}

// Only the WAV files of a text are converted, and both sides keep their time.
func TestTextWithWavAtAnotherRate(t *testing.T) {
	dir := folder(t, map[string][]byte{"m.wav": wav(44100, .5, .25), "eq.txt": []byte("Channel: L\nConvolution: m.wav\nConvolution: m.wav\nChannel: R\nDelay: 441 samples\nChannel: all\nFilter: ON PK Fc 1000 Hz Gain 6 dB Q 1\n")})
	p, err := Open(Source{Paths: in(dir, "eq.txt"), Rate: 44100})
	if err != nil {
		t.Fatal(err)
	}
	q, err := Open(Source{Paths: in(dir, "eq.txt"), Rate: 48000})
	if err != nil {
		t.Fatal(err)
	}
	if p.Rate != 44100 || q.Rate != 48000 || !q.AnyRate || p.Converted != 0 || q.Converted != 44100 {
		t.Errorf("%d and %d Hz, converted from %d and %d", p.Rate, q.Rate, p.Converted, q.Converted)
	}
	room := float64(Room(44100, 48000)) / 48000
	for ch := range 2 {
		for _, f := range []float64{20, 300, 1000, 5000} {
			want := total(p.Profile, ch, f) * cmplx.Exp(complex(0, -2*math.Pi*f*room))
			if d := cmplx.Abs(total(q.Profile, ch, f)/want - 1); d > .01 { // the filter itself differs a little between the rates
				t.Errorf("side %d, %g Hz: %.4f off", ch, f, d)
			}
		}
	}
}
