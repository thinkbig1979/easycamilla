package importer

import (
	"math"
	"math/cmplx"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// realFiles are files from other programs that may not be in this repository.
// REAL_FILTERS is the folder that holds them.
func realFiles(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv("REAL_FILTERS")
	if dir == "" {
		t.Skip("REAL_FILTERS is not set")
	}
	return filepath.Join(dir, name)
}

func TestRealWavs(t *testing.T) {
	b, err := Open(Source{Paths: []string{realFiles(t, "ash/mono.wav")}})
	if err != nil || !b.AskBoth || b.Rate != 44100 || len(b.Channels[0][0].Taps) != 1024 {
		t.Errorf("%+v, %v", b, err)
	}
	b, err = Open(Source{Paths: []string{realFiles(t, "ash/stereo.wav")}})
	if err != nil || b.AskBoth || b.Ask || len(b.Channels[1][0].Taps) != 1024 {
		t.Errorf("%+v, %v", b, err)
	}
	if _, err := Open(Source{Paths: []string{realFiles(t, "78curves/RIAA.csv")}}); err == nil {
		t.Error("imports a table")
	}
}

func TestRealTexts(t *testing.T) {
	for name, want := range map[string]string{
		"78curves/config.txt":          "no filter is switched on in this file",
		"ash/convolution-template.txt": "with only its name",
	} {
		if _, err := Open(Source{Paths: []string{realFiles(t, name)}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		} else {
			t.Log(err)
		}
	}
}

func (c chain) curveAt(f float64) (sum float64) {
	for _, g := range c.curves {
		i := 0
		for i < len(g.points) && g.points[i].f <= f {
			i++
		}
		sum += g.between(i, f)
	}
	return sum
}

// The highest error of each real curve, from 20 Hz to 20 kHz.
func TestRealCurves(t *testing.T) {
	for _, name := range []string{"ash/airpods2.txt", "ash/graphiceq.txt", "desk.txt"} {
		raw, err := os.ReadFile(realFiles(t, name))
		if os.IsNotExist(err) {
			continue
		}
		p := &texts{}
		if err := p.main(".", name, raw, []int{0, 1}); err != nil {
			t.Fatal(err)
		}
		for _, rate := range []int{44100, 48000, 96000} {
			b, err := openText(".", name, raw, rate)
			if err != nil {
				t.Fatal(err)
			}
			for side := range 2 {
				taps, worst := b.Channels[side][0].Taps, 0.
				for i := range 200 {
					f := 20 * math.Pow(1000, float64(i)/199)
					worst = max(worst, math.Abs(dB(cmplx.Abs(response(taps, f, float64(rate))))-p.sides[side].curveAt(f)-p.sides[side].preamp))
				}
				if t.Logf("%s, %d Hz: %v, %d taps, %.3f dB", name, rate, b.Facts, len(taps), worst); worst > .1 {
					t.Error("too far from the curve")
				}
			}
		}
	}
	// A table as a curve, which is not how a .csv is imported.
	raw, err := os.ReadFile(realFiles(t, "78curves/Columbia_78_-_300N-16.csv"))
	if err != nil {
		t.Fatal(err)
	}
	s := "GraphicEQ: " + strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(string(raw)), "\n", "; "), "\t", " ")
	if b := mustText(t, 48000, s); len(b.Channels[0][0].Taps) == 0 {
		t.Error("no filter")
	}
}
