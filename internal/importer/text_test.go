package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"encoding/binary"
)

func text(t *testing.T, rate int, s string) (*Bundle, error) {
	t.Helper()
	return Open(Source{Paths: in(folder(t, map[string][]byte{"eq.txt": []byte(s)}), "eq.txt"), Rate: rate})
}

func mustText(t *testing.T, rate int, s string) *Bundle {
	t.Helper()
	b, err := text(t, rate, s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return b
}

// response is the exact response of an FIR at one frequency.
func response(taps []float64, f, rate float64) complex128 {
	w := -2 * math.Pi * f / rate
	var re, im float64
	for i, v := range taps {
		s, c := math.Sincos(w * float64(i))
		re += v * c
		im += v * s
	}
	return complex(re, im)
}

func dB(v float64) float64 { return 20 * math.Log10(v) }

// The values come from scipy, see testdata/golden.py.
func TestFiltersAgainstScipy(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text string
		Rate       int
		Freq       []float64
		Re, Im     []float64
		Curve      bool // has corners, so it is followed within 0.1 dB
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 100 {
		t.Fatal(len(cases), err)
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/%d", c.Name, c.Rate), func(t *testing.T) {
			t.Parallel()
			if name, ok := strings.CutPrefix(c.Text, "file:"); ok {
				raw, err := os.ReadFile(filepath.Join("testdata", name))
				if err != nil {
					t.Fatal(err)
				}
				c.Text = string(raw)
			}
			b := mustText(t, c.Rate, c.Text)
			for ch := range 2 {
				taps, worst, top := b.Channels[ch][0].Taps, 0., 0.
				for i, f := range c.Freq {
					want := complex(c.Re[i], c.Im[i])
					got := response(taps, f, float64(c.Rate))
					if c.Curve { // at each frequency by itself
						top, worst = 1, max(worst, cmplx.Abs(got/want-1))
						continue
					}
					top = max(top, cmplx.Abs(want))
					worst = max(worst, cmplx.Abs(got-want))
				}
				if ch == 0 {
					t.Logf("%-32s %6d Hz %7d taps %6.1f dB", c.Name, c.Rate, len(taps), dB(worst/top))
				}
				if limit := map[bool]float64{true: -36, false: -100}[c.Curve]; dB(worst/top) > limit {
					t.Errorf("channel %d: %.1f dB off", ch, dB(worst/top))
				}
				if ch == 0 && slices.Equal(taps, b.Channels[1][0].Taps) {
					break
				}
			}
		})
	}
}

func flat(t *testing.T, b *Bundle, ch int) float64 {
	t.Helper()
	if taps := b.Channels[ch][0].Taps; len(taps) == 1 {
		return dB(taps[0])
	}
	t.Errorf("channel %d is not only a gain", ch)
	return 0
}

func TestChannelsPreampAndDelay(t *testing.T) {
	b := mustText(t, 48000, "Preamp: -1 dB\r\nChannel: R\r\nPreamp: -2 dB\r\nDelay: 0.145833333333333 ms\r\nDelay: 2.5 samples\r\nChannel: l # a note\r\nPreamp: 4 dB\r\nChannel: 1 2\r\nPreamp: -8dB\r\nChannel: ALL\r\nPreamp: -16 dB")
	if l, r := flat(t, b, 0), flat(t, b, 1); math.Abs(l+21) > 1e-9 || math.Abs(r+27) > 1e-9 {
		t.Errorf("left %v, right %v", l, r)
	}
	if len(b.Channels[0]) != 1 || b.Channels[1][1].Delay != 7+3 {
		t.Errorf("delay: %+v", b.Channels[1][1:])
	}
	if b.Kind != Text || b.Name != "eq" || b.AnyRate || b.Rate != 48000 {
		t.Errorf("%+v", b)
	}
	if b = mustText(t, 96000, "Delay: 0.145833333333333 ms\nDelay: 7 samples"); b.Channels[0][1].Delay != 14+7 {
		t.Errorf("at 96 kHz: %v", b.Channels[0][1].Delay)
	}
}

func TestIgnoredLinesAreListed(t *testing.T) {
	b := mustText(t, 48000, "\xef\xbb\xbfFilter Settings file\n\nRoom EQ V5.20\nDated: 1 Jan 2027\nEqualiser: Generic\n# a remark\n# Preamp: 20 dB\n#Filter 1: ON PK Fc 100 Hz Gain 3 dB Q 1\nFilter  1: ON  None\nDevice: all\nStage: post-mix\nFilter 2: ON PK Fc 100 Hz Gain -3 dB Q 1\nNotes:\x1b[2J caf\xe9")
	want := []string{"Line 1: Filter Settings file", "Line 3: Room EQ V5.20", "Line 4: Dated: 1 Jan 2027", "Line 5: Equaliser: Generic",
		"Line 7, switched off by #: Preamp: 20 dB", "Line 8, switched off by #: Filter 1: ON PK Fc 100 Hz Gain 3 dB Q 1", "Line 13: Notes:[2J café"}
	if !slices.Equal(b.Ignored, want) {
		t.Errorf("got  %q\nwant %q", b.Ignored, want)
	}
	// Windows also writes text as UTF-16.
	u := []byte{0xff, 0xfe}
	for _, c := range "Preamp: -3 dB\r\n" {
		u = append(u, byte(c), 0)
	}
	if b := mustText(t, 48000, string(u)); math.Abs(flat(t, b, 0)+3) > 1e-9 {
		t.Error("UTF-16 is not read")
	}
}

func TestTextRefuses(t *testing.T) {
	for s, want := range map[string]string{
		// Not exactly the same possible.
		"\nCopy: L=R":                 "line 2: Copy",
		"Device: Speakers":            "line 1: Device",
		"Stage: pre-mix":              "line 1: Stage",
		"If: sampleRate == 48000":     "line 1: If",
		"ElseIf: true":                "line 1: ElseIf",
		"Else:":                       "line 1: Else",
		"EndIf:":                      "line 1: EndIf",
		"Eval: a=1":                   "line 1: Eval",
		"Preamp: `a` dB":              "line 1: formulas",
		"VSTPlugin: Library a.dll":    "line 1: VSTPlugin",
		"LoudnessCorrection: State 1": "line 1: LoudnessCorrection",
		"Filter: ON IIR Order 2 Coefficients 1 0 0 1 0 0": "line 1: IIR",
		"Channel: L C": `"C"`,
		"Channel: 3":   `"3"`,
		"Channel:":     "line 1",
		"Filter: ON LSC Fc 100 Hz Gain 3 dB BW Oct 1": "BW",
		// Mistakes, which the original skips without a word.
		"preamp: -3 dB": `"Preamp"`,
		"filter 1: ON PK Fc 100 Hz Gain 3 dB Q 1":        `"Filter"`,
		"Filter 1: on PK Fc 100 Hz Gain 3 dB Q 1":        "ON or OFF",
		"Filter 1: PK Fc 100 Hz Gain 3 dB Q 1":           "ON or OFF",
		"Filter: ON pk Fc 100 Hz Gain 3 dB Q 1":          `"pk"`,
		"Filter: ON XY Fc 100 Hz":                        `"XY"`,
		"Filter: ON":                                     "line 1",
		"Filter: ON PK Fc 100 Hz Q 1":                    "Gain",
		"Filter: ON PK Gain 3 dB Q 1":                    "Fc",
		"Filter: ON PK Fc 100 Hz Gain 3 dB":              "Q",
		"Filter: ON AP Fc 100 Hz":                        "Q",
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q 1 BW Oct 1": "both",
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q 1 Q 2":      "twice",
		"Filter: ON PK Fc 100 Hz Gain x dB Q 1":          `"x"`,
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q":            "line 1",
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q NaN":        `"NaN"`,
		"Filter: ON PK Fc 100 Hz Gain 1e999 dB Q 1":      "1e999",
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q 0":          "Q",
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q -1":         "Q",
		"Filter: ON PK Fc 0 Hz Gain 3 dB Q 1":            "Fc",
		"Filter: ON PK Fc 24000 Hz Gain 3 dB Q 1":        "48 kHz it must be below 24000",
		"Filter: ON PK Fc 1,250 Hz Gain 3 dB Q 1":        "1250 or 1.25",
		"Filter: ON PK Fc 100 Hz Gain 3 dB Q 1 loud":     `"loud"`,
		"Filter: ON LP Fc 100 Hz Gain 3 dB":              "Gain",
		"Filter: ON PK 6 dB Fc 100 Hz Gain 3 dB Q 1":     "slope",
		"Filter: ON LSC 0 dB Fc 100 Hz Gain 3 dB":        "slope",
		"Filter: ON LSC 40 dB Fc 100 Hz Gain 20 dB":      "slope",
		"Filter: ON PK Fc 100 Hz Gain 300 dB Q 1":        "300",
		"Filter: ON PK Fc 5 Hz Gain 10 dB Q 30":          "line 1: this filter is too narrow",
		"Preamp: 3":                                      "line 1",
		"Preamp: three dB":                               "line 1",
		"Preamp: 95 dB\nPreamp: 95 dB":                   "too loud",
		"Delay: -1 ms":                                   "line 1",
		"Delay: 1":                                       "line 1",
		"Delay: 1 s":                                     "line 1",
		"Delay: 9000 ms":                                 "longer than 5 seconds",
		// No filter at all.
		"":                           "no filter",
		"hello":                      "no filter",
		"Filter 1: OFF PK Fc 100 Hz": "no filter",
		"# x\n# Preamp: -3 dB\n#Filter: ON LP Fc 100 Hz": "remove the #",
		"Preamp: -3 dB\x00":                          "not a text file",
		"Convolution: C:\\x\\a.wav":                  "with only its name",
		"Convolution: \\\\pc\\a.wav":                 "with only its name",
		"Convolution: /etc/a.wav":                    "with only its name",
		"Convolution: ../a.wav":                      "outside the folder",
		"Convolution: b/../../a.wav":                 "outside the folder",
		"Convolution: none.wav":                      "line 1: none.wav does not exist",
		"Convolution:":                               "line 1",
		strings.Repeat("Preamp: 0 dB\n", maxLines+1): "lines",
		strings.Repeat("Filter: ON PK Fc 100 Hz Gain 0 dB Q 1\n", maxFilters+1): "filters",
		strings.Repeat("x", maxTextBytes+1):                                     "too large",
	} {
		b, err := text(t, 48000, s)
		if err == nil {
			t.Errorf("%.60q is accepted: %+v", s, b.Channels[0][0].Name)
		} else if !strings.Contains(err.Error(), want) {
			t.Errorf("%.60q: got %q, want %q", s, err, want)
		}
	}
}

func TestConvolution(t *testing.T) {
	stereo, mono := pcm24(44100, 2, 1<<22, 1<<21, 0, 1<<20), wav(44100, 1, .5)
	files := map[string][]byte{"s.wav": stereo, "sub/m.wav": mono}
	use := func(s string) (*Bundle, error) {
		files["eq.txt"] = []byte(s)
		return Open(Source{Paths: in(folder(t, files), "eq.txt"), Rate: 44100})
	}
	for s, want := range map[string][2][]float64{
		"Convolution: s.wav":                         {{.5, 0}, {.25, .125}},
		"Convolution: sub\\m.wav":                    {{1, .5}, {1, .5}},
		"Channel: R\nConvolution: s.wav":             {{1}, {.5, 0}}, // the first channel of the file, for the first one selected
		"Convolution: s.wav\nConvolution: sub/m.wav": {{.5, .25, 0}, {.25, .25, .0625}},
		"Convolution: s.wav\nPreamp: 20 dB":          {{5, 0}, {2.5, 1.25}},
	} {
		b, err := use(s)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		if b.Rate != 44100 || b.Converted != 0 {
			t.Errorf("%s: %d Hz, converted from %d", s, b.Rate, b.Converted)
		}
		for ch := range 2 {
			if got := b.Channels[ch][0].Taps; len(got) != len(want[ch]) || distance(got, want[ch]) > 1e-12 {
				t.Errorf("%s, channel %d: %v, want %v", s, ch, got, want[ch])
			}
		}
	}
	b, _ := use("Convolution: s.wav\nConvolution: sub\\m.wav\nConvolution: s.wav")
	var names []string
	for _, o := range b.Originals {
		names = append(names, o.Name)
	}
	if !slices.Equal(names, []string{"eq.txt", "s.wav", "sub/m.wav"}) {
		t.Error(names)
	}
	files["other.wav"] = wav(48000, 1)
	if _, err := use("Convolution: s.wav\nConvolution: other.wav"); err == nil || !strings.Contains(err.Error(), "line 2: other.wav is for 48 kHz") {
		t.Error(err)
	}
	files["bad.wav"] = []byte("hello")
	if _, err := use("Convolution: bad.wav"); err == nil || !strings.Contains(err.Error(), "line 1: bad.wav: not a WAV") {
		t.Error(err)
	}
}

func distance(a, b []float64) (d float64) {
	for i := range min(len(a), len(b)) {
		d = max(d, math.Abs(a[i]-b[i]))
	}
	return d
}

// A link in the folder of the text file must not reach the rest of the disk.
func TestConvolutionStaysInTheFolder(t *testing.T) {
	outside := folder(t, map[string][]byte{"secret.wav": wav(48000, 1), "d/secret.wav": wav(48000, 1)})
	dir := folder(t, map[string][]byte{"a.txt": []byte("Convolution: link.wav"), "b.txt": []byte("Convolution: dir/secret.wav"), "c.txt": []byte("Convolution: pipe.wav"), "d.txt": []byte("Convolution: inside.wav"), "real.wav": wav(48000, 1)})
	for from, to := range map[string]string{"link.wav": filepath.Join(outside, "secret.wav"), "dir": filepath.Join(outside, "d"), "inside.wav": "real.wav"} {
		if err := os.Symlink(to, filepath.Join(dir, from)); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec.Command("mkfifo", filepath.Join(dir, "pipe.wav")).Run(); err != nil {
		t.Skip(err)
	}
	for name, want := range map[string]string{"a.txt": "outside the folder", "b.txt": "outside the folder", "c.txt": "not a file", "d.txt": ""} {
		_, err := Open(Source{Paths: in(dir, name)})
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}

func TestChooseTheTextFile(t *testing.T) {
	eq, off, prose, ok := []byte("Preamp: -3 dB\n"), []byte("# Preamp: -3 dB\n"), []byte("read me: first\n"), wav(48000, 1)
	for name, c := range map[string]struct {
		files map[string][]byte
		pick  []string // none: the folder
		kind  Kind
		want  string // error
	}{
		"text and prose":        {map[string][]byte{"eq.txt": eq, "readme.txt": prose}, nil, Text, ""},
		"text and its WAV":      {map[string][]byte{"eq.txt": []byte("Convolution: a.wav"), "a.wav": ok}, nil, Text, ""},
		"both dropped":          {map[string][]byte{"eq.txt": []byte("Convolution: a.wav"), "a.wav": ok}, []string{"a.wav", "eq.txt"}, Text, ""},
		"two texts":             {map[string][]byte{"a.txt": eq, "b.txt": eq}, nil, "", "2 corrections"},
		"three texts dropped":   {map[string][]byte{"a.txt": eq, "b.txt": eq, "c.txt": eq}, []string{"a.txt", "b.txt", "c.txt"}, "", "3 corrections"},
		"one on, one off":       {map[string][]byte{"a.txt": eq, "b.txt": off}, nil, Text, ""},
		"all off":               {map[string][]byte{"b.txt": off}, nil, "", "remove the #"},
		"WAV files and prose":   {map[string][]byte{"x L.wav": ok, "x R.wav": ok, "readme.txt": prose}, nil, WAV, ""},
		"a WAV it does not use": {map[string][]byte{"eq.txt": eq, "a.wav": ok}, []string{"eq.txt", "a.wav"}, "", "2 corrections"},
		"the .yml goes first":   {map[string][]byte{"r.yml": []byte(cavern), "r FL.wav": ok, "r FR.wav": ok, "eq.txt": eq}, nil, Cavern, ""},
		"only prose":            {map[string][]byte{"readme.txt": prose}, nil, "", "no correction"},
	} {
		dir := folder(t, c.files)
		paths := []string{dir}
		if c.pick != nil {
			paths = in(dir, c.pick...)
		}
		b, err := Open(Source{Paths: paths})
		if c.want != "" {
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want %q", name, err, c.want)
			}
		} else if err != nil || b.Kind != c.kind {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Random files, against the product of the formulas.
func TestRandomText(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	r := rand.New(rand.NewPCG(seed, 1))
	for range 40 {
		rate := []int{44100, 48000, 88200, 96000}[r.IntN(4)]
		var s strings.Builder
		var want [2][]func(f float64) complex128
		var delay [2]float64
		on := []int{0, 1}
		add := func(h func(f float64) complex128) {
			for _, ch := range on {
				want[ch] = append(want[ch], h)
			}
		}
		for range 1 + r.IntN(12) {
			switch r.IntN(6) {
			case 0:
				i := r.IntN(5)
				s.WriteString("Channel: " + []string{"L", "R", "all", "2 1", "1"}[i] + "\n")
				on = [][]int{{0}, {1}, {0, 1}, {0, 1}, {0}}[i]
			case 1:
				g := math.Round(r.Float64()*400-200) / 10
				fmt.Fprintf(&s, "Preamp: %g dB\n", g)
				add(func(float64) complex128 { return complex(math.Pow(10, g/20), 0) })
			case 2:
				n := r.IntN(50)
				fmt.Fprintf(&s, "Delay: %d samples\n", n)
				for _, ch := range on {
					delay[ch] += float64(n)
				}
			default:
				kind := []string{"PK", "LPQ", "HPQ", "NO", "AP", "LSC", "HSC", "BP"}[r.IntN(8)]
				fc, q, g := math.Round(20*math.Pow(900, r.Float64())), math.Round(30+r.Float64()*300)/100, 0.
				fmt.Fprintf(&s, "Filter: ON %s Fc %g Hz", kind, fc)
				if kind == "PK" || kind == "LSC" || kind == "HSC" {
					g = math.Round(r.Float64()*300-150) / 10
					fmt.Fprintf(&s, " Gain %g dB", g)
				}
				fmt.Fprintf(&s, " Q %g\n", q)
				add(func(f float64) complex128 { return cookbook(kind, fc, q, g, f, float64(rate)) })
			}
		}
		if len(want[0])+len(want[1]) == 0 && delay == [2]float64{} {
			continue
		}
		b, err := text(t, rate, s.String())
		if err != nil {
			if strings.Contains(err.Error(), "almost silent") || strings.Contains(err.Error(), "too loud") {
				continue
			}
			t.Fatalf("seed %d: %v\n%s", seed, err, &s)
		}
		for ch := range 2 {
			top, worst := 0., 0.
			for i := range 24 {
				f := 5 * math.Pow(4000, float64(i)/23)
				h := complex(1, 0)
				for _, x := range want[ch] {
					h *= x(f)
				}
				top, worst = max(top, cmplx.Abs(h)), max(worst, cmplx.Abs(response(b.Channels[ch][0].Taps, f, float64(rate))-h))
			}
			// The bound holds against the highest gain, which can lie between these points.
			if dB(worst/top) > -94 {
				t.Errorf("seed %d, %d Hz, channel %d: %.1f dB off\n%s", seed, rate, ch, dB(worst/top), &s)
			}
			got := 0.
			if len(b.Channels[ch]) > 1 {
				got = b.Channels[ch][1].Delay
			}
			if got != delay[ch] {
				t.Errorf("seed %d: delay %v, want %v\n%s", seed, got, delay[ch], &s)
			}
		}
	}
}

// cookbook is the response from the analog prototype, not from coefficients.
func cookbook(kind string, fc, q, g, f, rate float64) complex128 {
	s := complex(0, math.Tan(math.Pi*f/rate)/math.Tan(math.Pi*fc/rate))
	a := complex(math.Pow(10, g/40), 0)
	sq, iq := cmplx.Sqrt(a), complex(1/q, 0)
	switch kind {
	case "PK":
		return (s*s + s*a*iq + 1) / (s*s + s*iq/a + 1)
	case "LPQ":
		return 1 / (s*s + s*iq + 1)
	case "HPQ":
		return s * s / (s*s + s*iq + 1)
	case "BP":
		return s * iq / (s*s + s*iq + 1)
	case "NO":
		return (s*s + 1) / (s*s + s*iq + 1)
	case "AP":
		return (s*s - s*iq + 1) / (s*s + s*iq + 1)
	case "LSC":
		return a * (s*s + s*sq*iq + a) / (a*s*s + s*sq*iq + 1)
	}
	return a * (a*s*s + s*sq*iq + 1) / (s*s + s*sq*iq + a)
}

// CamillaDSP has filters of its own. They must do the same as our FIR.
func TestFiltersAgainstCamillaDSP(t *testing.T) {
	bin, err := exec.LookPath("camilladsp")
	if err != nil {
		t.Skip("camilladsp is not installed")
	}
	type obj = map[string]any
	for name, c := range map[string]struct {
		text   string
		filter obj
	}{
		"PK":      {"PK Fc 63 Hz Gain -7.5 dB Q 3.2", obj{"type": "Peaking", "freq": 63., "gain": -7.5, "q": 3.2}},
		"PK, BW":  {"PK Fc 3000 Hz Gain 8 dB BW Oct 0.7", obj{"type": "Peaking", "freq": 3000., "gain": 8., "bandwidth": .7}},
		"LP":      {"LP Fc 8000 Hz", obj{"type": "Lowpass", "freq": 8000., "q": math.Sqrt2 / 2}},
		"HPQ":     {"HPQ Fc 25 Hz Q 0.6", obj{"type": "Highpass", "freq": 25., "q": .6}},
		"NO":      {"NO Fc 50 Hz Q 30", obj{"type": "Notch", "freq": 50., "q": 30.}},
		"BP":      {"BP Fc 1000 Hz Q 2", obj{"type": "Bandpass", "freq": 1000., "q": 2.}},
		"AP":      {"AP Fc 900 Hz Q 0.7", obj{"type": "Allpass", "freq": 900., "q": .7}},
		"LSC":     {"LSC Fc 105 Hz Gain 6.5 dB Q 0.7", obj{"type": "Lowshelf", "freq": 105., "gain": 6.5, "q": .7}},
		"HSC":     {"HSC Fc 9000 Hz Gain -4 dB Q 0.7", obj{"type": "Highshelf", "freq": 9000., "gain": -4., "q": .7}},
		"LSC 6":   {"LSC 6 dB Fc 300 Hz Gain 5 dB", obj{"type": "Lowshelf", "freq": 300., "gain": 5., "slope": 6.}},
		"HS none": {"HS Fc 1000 Hz Gain -3 dB", obj{"type": "Highshelf", "freq": 1000., "gain": -3., "slope": 10.8}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			taps := mustText(t, 48000, "Filter: ON "+c.text).Channels[0][0].Taps
			n := 1024 * (len(taps)/1024 + 1)
			dir, le := t.TempDir(), binary.LittleEndian
			in := le.AppendUint64(nil, math.Float64bits(1))
			in = append(in, make([]byte, 8*(n-1))...)
			if err := os.WriteFile(filepath.Join(dir, "in"), in, 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, _ := json.Marshal(obj{
				"devices": obj{"samplerate": 48000, "chunksize": 1024,
					"capture":  obj{"type": "RawFile", "channels": 1, "filename": filepath.Join(dir, "in"), "format": "F64_LE"},
					"playback": obj{"type": "File", "channels": 1, "filename": filepath.Join(dir, "out"), "format": "F64_LE"}},
				"filters":  obj{"f": obj{"type": "Biquad", "parameters": c.filter}},
				"pipeline": []obj{{"type": "Filter", "channels": []int{0}, "names": []string{"f"}}},
			})
			if err := os.WriteFile(filepath.Join(dir, "c.yml"), cfg, 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(bin, filepath.Join(dir, "c.yml")).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "out"))
			if err != nil || len(raw) < 8*len(taps) {
				t.Fatal(len(raw), err)
			}
			got := make([]float64, len(raw)/8)
			_ = binary.Read(bytes.NewReader(raw), le, got)
			// The sum of the differences bounds the error at every frequency.
			sum, energy := 0., 0.
			for i, v := range got {
				if i < len(taps) {
					sum += math.Abs(v - taps[i])
				} else {
					sum += math.Abs(v)
				}
				energy += v * v
			}
			t.Logf("%-8s %6d taps, at most %.1f dB apart", name, len(taps), dB(sum/math.Sqrt(energy)))
			if dB(sum/math.Sqrt(energy)) > -99 {
				t.Errorf("up to %.1f dB apart", dB(sum/math.Sqrt(energy)))
			}
		})
	}
}

// Nothing that comes from a file may crash, hang or use much memory.
func FuzzText(f *testing.F) {
	for _, s := range []string{"Preamp: -6.5 dB\nFilter 1: ON PK Fc 50.0 Hz Gain -10.0 dB Q 2.50\n", "Channel: L R\nDelay: 5 ms\nFilter: ON LSC 10.8 dB Fc 300 Hz Gain 5 dB\n",
		"GraphicEQ: 20 1.0; 100 -0.0; 1000 20\n", "Convolution: a.wav\n", "# Filter: ON HS 12 dB Fc 20000 Hz Gain -18 dB\n", "If: a\nEval: `x`\n", "\xff\xfeP\x00", "Filter: ON PK Fc 1.250 Hz Gain 1,5 dB BW Oct 0.1\r",
		"Channel: L\nInclude: l.txt\nChannel: R\nInclude: s/r.txt\n", "Include: l.txt\nPreamp: 1 dB\nInclude: eq.txt\n", "Include: c.txt\nInclude: ../x.txt\n"} {
		f.Add([]byte(s))
	}
	dir := f.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "s"), 0o700); err != nil {
		f.Fatal(err)
	}
	for name, b := range map[string][]byte{"a.wav": wav(48000, 1, .5), "l.txt": []byte("Channel: L\nPreamp: -1 dB\nConvolution: a.wav\n"), "s/r.txt": []byte(peak), "c.txt": []byte("Include: l.txt\nInclude: c.txt\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			f.Fatal(err)
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		start := time.Now()
		b, err := openText(dir, "eq.txt", raw, 48000)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("took %v", d)
		}
		if err != nil {
			return
		}
		for _, chain := range b.Channels {
			for _, v := range chain[0].Taps {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					t.Fatal("not a number in the filter")
				}
			}
		}
	})
}

// The longest filter there can be, and the most work.
func BenchmarkLongest(b *testing.B) {
	narrow := "Filter: ON PK Fc 20 Hz Gain 12 dB Q 11\n"
	for name, text := range map[string]string{"one": narrow, "two sides": "Channel: L\n" + narrow + "Channel: R\nPreamp: 1 dB\n" + narrow,
		"curve": "GraphicEQ: 10 -40; 20 -16; 30 -6; 60 -12; 75 -3; 1000 -5; 20000 -11\n", "most filters": strings.Repeat("Filter: ON PK Fc 20 Hz Gain 0.1 dB Q 10\n", maxFilters)} {
		for _, rate := range []int{48000, 96000, 192000} {
			b.Run(fmt.Sprintf("%s/%d", name, rate), func(b *testing.B) {
				for b.Loop() {
					x, err := openText(".", "x.txt", []byte(text), rate)
					if err != nil {
						b.Fatal(err)
					}
					b.ReportMetric(float64(len(x.Channels[0][0].Taps)), "taps")
				}
			})
		}
	}
}

// The dialog and the terminal show what each side gets.
func TestTextTellsWhatItDoes(t *testing.T) {
	for s, want := range map[string][]string{
		"Preamp: -6 dB\nFilter: ON LP Fc 100 Hz\nFilter: ON HP Fc 20 Hz\nDelay: 1 ms": {"Both sides: 2 filters, volume -6 dB, delay 1 ms"},
		"Channel: L\nFilter: ON LP Fc 100 Hz\nDelay: 7 samples":                       {"Left: 1 filter, delay 0.15 ms", "Right: no change", "Line 3: a delay in samples lasts another time at another sample rate"},
		"Delay: 4000 ms": {"Both sides: delay 4000 ms"},
		"Preamp: 3 dB\nChannel: R\nPreamp: -1.5 dB": {"Left: volume +3 dB", "Right: volume +1.5 dB"},
	} {
		if b := mustText(t, 48000, s); !slices.Equal(b.Facts, want) {
			t.Errorf("%q: %q, want %q", s, b.Facts, want)
		}
	}
	dir := folder(t, map[string][]byte{"s.wav": pcm24(48000, 2, 1<<20, 1<<20), "a.txt": []byte("Convolution: s.wav")})
	if _, err := Open(Source{Paths: in(dir, "a.txt")}); err != nil {
		t.Fatal(err)
	} else if b, _ := Open(Source{Paths: in(dir, "a.txt")}); !slices.Equal(b.Facts, []string{"Left: s.wav, channel 1", "Right: s.wav, channel 2"}) {
		t.Errorf("%q", b.Facts)
	}
}

func TestFilesOfOtherPrograms(t *testing.T) {
	for name, want := range map[string]struct{ fact, ignored string }{
		"autoeq/HD 600 ParametricEQ.txt": {"Both sides: 10 filters, volume -6.3 dB", ""},
		"rew-style.txt":                  {"Both sides: 5 filters", "Line 1: Filter Settings file|Line 3: Room EQ V5.31.3|Line 4: Dated: 1 Jan 2027 12:00:00|Line 6: Notes:|Line 8: Equaliser: Generic|Line 9: Average 1|Line 16, switched off: Filter  7: OFF PK       Fc  100.0 Hz  Gain  12.00 dB  Q  1.000"},
	} {
		b, err := Open(Source{Paths: []string{filepath.Join("testdata", name)}})
		if err != nil || b.Facts[0] != want.fact || strings.Join(b.Ignored, "|") != want.ignored {
			t.Errorf("%s: %+v, %v", name, b, err)
		}
	}
}

func TestGraphicEQ(t *testing.T) {
	// A space of the decimals, the order, and the end of the line do not matter.
	same := []string{"GraphicEQ: 20 -3; 26.303 -3; 1000 4.5; 16000 0", "GraphicEQ:1000 4,5;16000 -0.0; 20 -3;26.303 -3;26.303 -3;\r\n", "GraphicEQ: 20 -5; 26.303 -5; 1000 2.5; 16000 -2\nGraphicEQ: 500 2"}
	var first []float64
	for _, s := range same {
		b := mustText(t, 48000, s)
		taps := b.Channels[0][0].Taps
		if first == nil {
			first = taps
			if b.Facts[0] != "Both sides: curve with 4 points" || !b.AnyRate {
				t.Errorf("%q", b.Facts)
			}
		}
		if len(taps) != len(first) || distance(taps, first) > 1e-9 {
			t.Errorf("%q differs by %g", s, distance(taps, first))
		}
		for f, want := range map[float64]float64{5: -3, 20: -3, 26: -3, 1000: 4.5, 4000: 2.25, 16000: 0, 21000: 0} {
			if got := dB(cmplx.Abs(response(taps, f, 48000))); math.Abs(got-want) > .1 {
				t.Errorf("%q: %.3f dB at %g Hz, want %g", s, got, f, want)
			}
		}
	}
	// One point is a volume. With filters, all of it adds up.
	if b := mustText(t, 48000, "GraphicEQ: 100 -6\nPreamp: 2 dB"); math.Abs(flat(t, b, 1)+4) > 1e-9 {
		t.Error("one point")
	}
	b := mustText(t, 48000, "GraphicEQ: 100 -6; 10000 6\nFilter: ON PK Fc 1000 Hz Gain -9 dB Q 2\nPreamp: 1 dB")
	if got := dB(cmplx.Abs(response(b.Channels[0][0].Taps, 1000, 48000))); math.Abs(got+8) > .1 {
		t.Errorf("curve, filter and preamp: %.3f dB", got)
	}
	for s, want := range map[string]string{
		"\nGraphicEQ:": "line 2: the curve has no points", "GraphicEQ: ;": "no points", "GraphicEQ: 20": "line 1", "GraphicEQ: 20 1 2": "line 1", "GraphicEQ: 20 x": `"x"`,
		"GraphicEQ: 0 1; 20 2": "more than 0 Hz", "GraphicEQ: -5 1": "more than 0 Hz", "GraphicEQ: 20 1; 20 2": "20 Hz is given twice", "GraphicEQ: 20 400": "400 dB is too much",
		"GraphicEQ: 20 1, 30 2": "line 1", "graphiceq: 20 1": `"GraphicEQ"`, "GraphicEQ: 1000 -60; 1000.001 60": "too steep",
		"GraphicEQ: " + strings.Repeat("20 1;", maxPoints+1):                       "points",
		"GraphicEQ: 20 1; 30 2\n" + strings.Repeat("GraphicEQ: 20 1\n", maxCurves): "more than 16 GraphicEQ lines",
	} {
		if _, err := text(t, 48000, s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60q: %v, want %q", s, err, want)
		}
	}
	if b := mustText(t, 48000, "GraphicEQ: 20 -300; 30 0"); b.Rate != 48000 { // silence below 20 Hz is fine
		t.Error(b)
	}
}
