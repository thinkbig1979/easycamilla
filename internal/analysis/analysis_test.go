package analysis

import (
	"math"
	"testing"

	"easycamilla/internal/importer"
)

func profile(rate int, channels ...[]importer.Filter) *importer.Profile {
	return &importer.Profile{Rate: rate, Channels: channels}
}

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.01 {
		t.Errorf("%s: got %.3f, want %.3f", name, got, want)
	}
}

func impulse(at int, gain float64) importer.Filter {
	taps := make([]float64, at+1)
	taps[at] = gain
	return importer.Filter{Taps: taps}
}

func TestFlatFilters(t *testing.T) {
	// 0.5 and 0.25 are -6.02 and -12.04 dB at every frequency.
	r := Analyse(profile(48000, []importer.Filter{impulse(3, .5)}, []importer.Filter{impulse(0, .5), impulse(0, .5)}))
	near(t, "peak 0", r.PeakGain[0], -6.02)
	near(t, "peak 1", r.PeakGain[1], -12.04)
	near(t, "trim", r.Trim, 10*math.Log10((.25+.0625)/2))
	near(t, "attenuation", r.Attenuation, 0)
	if r.AlignSamples != 0 {
		t.Errorf("align %d, want 0", r.AlignSamples)
	}
}

func TestBoostAndLatency(t *testing.T) {
	r := Analyse(profile(48000, []importer.Filter{impulse(4096, 2)}, []importer.Filter{impulse(4096, 1), {Delay: 10}}))
	near(t, "attenuation", r.Attenuation, -6.02)
	if r.AlignSamples != 4096 {
		t.Errorf("align %d, want 4096", r.AlignSamples)
	}
}

func TestPeakOfNonFlatFilter(t *testing.T) {
	// 1 + z^-1 is +6.02 dB at DC and nothing at Nyquist.
	r := Analyse(profile(48000, []importer.Filter{{Taps: []float64{1, 1}}}))
	near(t, "peak", r.PeakGain[0], 6.02)
	if r.Loudness[0] >= 6.02 || r.Loudness[0] < 5 {
		t.Errorf("loudness %.2f", r.Loudness[0])
	}
}

func TestKWeighting(t *testing.T) { // values from ITU-R BS.1770
	near(t, "1 kHz", db(kWeight(1000)), 0.698)
	near(t, "100 Hz", db(kWeight(100)), -1.133)
}

// A converted filter starts later. The bypass path must wait as long, and the
// level stays the same.
func TestConvertedFilterAndBypassAreAligned(t *testing.T) {
	p := profile(44100, []importer.Filter{impulse(0, .5)}, []importer.Filter{impulse(0, .25), {Delay: 30}})
	q, err := importer.Convert(p, 48000)
	if err != nil {
		t.Fatal(err)
	}
	a, b := Analyse(p), Analyse(q)
	if want := importer.Room(44100, 48000); a.AlignSamples != 0 || b.AlignSamples != want || want < 48 {
		t.Errorf("bypass waits %d samples, the filter %d", b.AlignSamples, want)
	}
	near(t, "trim", b.Trim, a.Trim)
	if math.Abs(b.PeakGain[0]-a.PeakGain[0]) > .01 {
		t.Errorf("peak %.3f dB, was %.3f", b.PeakGain[0], a.PeakGain[0])
	}
}

// A peak as narrow as the filter is long, halfway between two points of a
// transform of the same length. With fewer points it is 4 dB too low, and the
// headroom too small.
func TestNarrowPeakBetweenTwoPoints(t *testing.T) {
	const n = 1 << 17
	taps := make([]float64, n)
	for i := range taps {
		taps[i] = 2. / n * math.Cos(2*math.Pi*(4096+.5)*float64(i)/n)
	}
	r := Analyse(&importer.Profile{Rate: 48000, Channels: [][]importer.Filter{{{Taps: taps}}}})
	if math.Abs(r.PeakGain[0]) > .1 {
		t.Errorf("peak %.2f dB, want 0", r.PeakGain[0])
	}
}
