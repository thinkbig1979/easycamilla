package importer

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pcm24 is a WAV file with these samples, interleaved, as 24-bit integers.
func pcm24(rate, channels int, v ...int32) []byte {
	var b bytes.Buffer
	w := func(x any) { binary.Write(&b, binary.LittleEndian, x) }
	b.WriteString("RIFF")
	w(uint32(36 + 3*len(v)))
	b.WriteString("WAVEfmt ")
	for _, x := range []any{uint32(16), uint16(1), uint16(channels), uint32(rate), uint32(rate * 3 * channels), uint16(3 * channels), uint16(24)} {
		w(x)
	}
	b.WriteString("data")
	w(uint32(3 * len(v)))
	for _, s := range v {
		b.Write([]byte{byte(s), byte(s >> 8), byte(s >> 16)})
	}
	return b.Bytes()
}

func folder(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func in(dir string, names ...string) (paths []string) {
	for _, n := range names {
		paths = append(paths, filepath.Join(dir, n))
	}
	return paths
}

func TestStereoWavIsSplitExactly(t *testing.T) {
	dir := folder(t, map[string][]byte{"Desk.wav": pcm24(44100, 2, 1<<22, -1, 3, 1<<21)})
	for _, paths := range [][]string{{dir}, in(dir, "Desk.wav")} {
		b, err := Open(Source{Paths: paths})
		if err != nil {
			t.Fatal(err)
		}
		if b.Kind != WAV || b.Rate != 44100 || b.Ask || len(b.Channels) != 2 {
			t.Fatalf("%+v", b)
		}
		const lsb = 1. / (1 << 23)
		if l, r := b.Channels[0][0].Taps, b.Channels[1][0].Taps; !slices.Equal(l, []float64{.5, 3 * lsb}) || !slices.Equal(r, []float64{-lsb, .25}) {
			t.Errorf("left %v, right %v", l, r)
		}
	}
	// The user can swap the sides of a stereo file too.
	b, err := Open(Source{Paths: in(dir, "Desk.wav"), Left: "2"})
	if err != nil || b.Channels[0][0].Taps[1] != .25 || b.Sides[0] != "Desk.wav, channel 2" {
		t.Error(b, err)
	}
}

func TestSidesFromTheNames(t *testing.T) {
	l, r := wav(48000, .5), wav(48000, .25)
	for _, c := range []struct {
		left, right string
		ask         bool
	}{
		{"x L.wav", "x R.wav", false}, {"x_l.wav", "x_r.wav", false}, {"x-FL.WAV", "x-FR.WAV", false}, {"Left.wav", "right.wav", false},
		{"room (left).wav", "room (right).wav", false}, {"L.wav", "FR.wav", false},
		{"1.wav", "2.wav", true}, {"Left speaker.wav", "Right speaker.wav", true}, {"a L.wav", "b L.wav", true}, {"small.wav", "tall.wav", true},
		{"x L.wav", "y.wav", true}, {"roomL.wav", "roomR.wav", true},
	} {
		dir := folder(t, map[string][]byte{c.left: l, c.right: r})
		for _, paths := range [][]string{{dir}, in(dir, c.left, c.right), in(dir, c.right, c.left)} {
			b, err := Open(Source{Paths: paths})
			if err != nil {
				t.Errorf("%s: %v", c.left, err)
				continue
			}
			if b.Ask != c.ask || !c.ask && (b.Sides[0] != c.left || b.Channels[0][0].Taps[0] != .5) {
				t.Errorf("%s + %s: ask %v, sides %v", c.left, c.right, b.Ask, b.Sides)
			}
			if b, err = Open(Source{Paths: paths, Left: c.right}); err != nil || b.Ask || b.Sides[0] != c.right || b.Channels[0][0].Taps[0] != .25 {
				t.Errorf("%s as left: %+v, %v", c.right, b, err)
			}
		}
	}
}

func TestOpenRefuses(t *testing.T) {
	ok := wav(48000, 1)
	long := make([]float32, maxSeconds*48000+1)
	long[0] = 1
	for name, c := range map[string]struct {
		files map[string][]byte
		paths []string // none: the folder
		left  string
		want  string
	}{
		"nothing":          {nil, nil, "", "no correction"},
		"one side":         {map[string][]byte{"x L.wav": ok}, nil, "", "left speaker only"},
		"the other side":   {map[string][]byte{"x_right.wav": ok}, nil, "", "right speaker only"},
		"a table":          {map[string][]byte{"a.csv": []byte("20\t20\n")}, []string{"a.csv"}, "", "can be a measurement"},
		"three files":      {map[string][]byte{"a.wav": ok, "b.wav": ok, "c.wav": ok}, nil, "", "3 corrections"},
		"surround":         {map[string][]byte{"a.wav": pcm24(48000, 6, 1, 1, 1, 1, 1, 1)}, nil, "", "6 channels"},
		"stereo and mono":  {map[string][]byte{"a.wav": pcm24(48000, 2, 1, 1), "b.wav": ok}, nil, "", "2 channels"},
		"other rate":       {map[string][]byte{"a L.wav": ok, "a R.wav": wav(44100, 1)}, nil, "", "different sample rates"},
		"strange rate":     {map[string][]byte{"a.wav": pcm24(0, 2, 1, 1)}, nil, "", "sample rate"},
		"a silent side":    {map[string][]byte{"a.wav": pcm24(48000, 2, 1<<20, 0)}, nil, "", "all zeros"},
		"almost silent":    {map[string][]byte{"a L.wav": ok, "a R.wav": wav(48000, 1e-9)}, nil, "", "almost silent"},
		"huge values":      {map[string][]byte{"a L.wav": ok, "a R.wav": wav(48000, 1e30)}, nil, "", "too loud"},
		"a recording":      {map[string][]byte{"a L.wav": wav(48000, long...), "a R.wav": ok}, nil, "", "recording"},
		"another type":     {map[string][]byte{"a.flac": ok}, []string{"a.flac"}, "", "cannot import a.flac"},
		"missing file":     {nil, []string{"a.wav"}, "", "no such file"},
		"unknown answer":   {map[string][]byte{"a.wav": ok, "b.wav": ok}, nil, "c.wav", "not one of"},
		"mixed":            {map[string][]byte{"a.wav": ok, "b.flac": ok}, []string{"a.wav", "b.flac"}, "", "cannot import b.flac"},
		"two exports":      {map[string][]byte{"a.yml": nil, "b.yml": nil}, []string{"a.yml", "b.yml"}, "", "one export at a time"},
		"same file twice":  {map[string][]byte{"a.wav": ok}, []string{"a.wav", "a.wav"}, "", "same name"},
		"same name, twice": {map[string][]byte{"l/a.wav": ok, "r/a.wav": ok}, []string{"l/a.wav", "r/a.wav"}, "", "same name"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := folder(t, c.files)
			paths := []string{dir}
			if c.paths != nil {
				paths = in(dir, c.paths...)
			}
			if _, err := Open(Source{Paths: paths, Left: c.left}); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
	if _, err := Open(Source{}); err == nil {
		t.Error("accepts no files")
	}
}

// A named pipe would wait for ever, and a sparse file can claim any size.
func TestOpenDoesNotHang(t *testing.T) {
	dir := t.TempDir()
	pipe, big := filepath.Join(dir, "a.wav"), filepath.Join(dir, "b.wav")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, 1<<40); err != nil {
		t.Skip(err)
	}
	for path, want := range map[string]string{pipe: "not a file", big: "too large"} {
		done := make(chan error, 1)
		go func() { _, err := Open(Source{Paths: []string{path}}); done <- err }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v", path, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: hangs", path)
		}
	}
}

func TestDroppedExportGoesFirst(t *testing.T) {
	ok := wav(48000, .5, .25)
	dir := write(t, cavern, ok, ok)
	for _, paths := range [][]string{{dir}, in(dir, "r.yml"), in(dir, "r FL.wav", "r.yml", "r FR.wav")} {
		b, err := Open(Source{Paths: paths})
		if err != nil || b.Kind != Cavern || b.File != filepath.Join(dir, "r.yml") || b.Channels[1][1].Delay != 12 {
			t.Errorf("%v: %+v, %v", paths, b, err)
		}
	}
	// Without the .yml, the delay in it is lost: the user chose the WAV files.
	if b, err := Open(Source{Paths: in(dir, "r FL.wav", "r FR.wav")}); err != nil || b.Kind != WAV {
		t.Error(b, err)
	}
}

func TestMadeFilesReadBackExactly(t *testing.T) {
	b := &Bundle{Profile: made(48000, [2]side{{taps: []float64{1. / 3, math.Pi}}, {taps: []float64{-1e-17}, delay: 7}})}
	dir := folder(t, b.Made())
	p, err := Load(filepath.Join(dir, MadeFile))
	if err != nil {
		t.Fatal(err)
	}
	if p.Rate != 48000 || !slices.Equal(p.Channels[0][0].Taps, []float64{1. / 3, math.Pi}) || p.Channels[1][0].Taps[0] != -1e-17 || p.Channels[1][1].Delay != 7 || len(p.Channels[0]) != 1 {
		t.Errorf("%+v", p)
	}
}

// Many headphone filters are one mono file. That is asked, not guessed.
func TestOneFilterForBothSides(t *testing.T) {
	dir := folder(t, map[string][]byte{"HD 600.wav": wav(44100, .5)})
	b, err := Open(Source{Paths: in(dir, "HD 600.wav")})
	if err != nil || !b.AskBoth || b.Ask || b.Rate != 44100 {
		t.Fatalf("%+v, %v", b, err)
	}
	b, err = Open(Source{Paths: in(dir, "HD 600.wav"), Both: true})
	if err != nil || b.AskBoth || len(b.Channels) != 2 || b.Channels[0][0].Taps[0] != .5 || b.Channels[1][0].Taps[0] != .5 || b.Name != "HD 600" {
		t.Errorf("%+v, %v", b, err)
	}
	for name, files := range map[string]map[string][]byte{
		"a clear side": {"x L.wav": wav(48000, 1)},
		"stereo":       {"x.wav": pcm24(48000, 2, 1<<22, 1<<22)},
		"two files":    {"a.wav": wav(48000, 1), "b.wav": wav(48000, 1)},
	} {
		if _, err := Open(Source{Paths: []string{folder(t, files)}, Both: true}); err == nil {
			t.Errorf("%s: used for both sides", name)
		}
	}
}

// Impulse responses for Android have another extension, and wild names.
func TestIrsIsWav(t *testing.T) {
	name := "[HD 600]  a%2Fb (v1).irs"
	dir := folder(t, map[string][]byte{name: pcm24(48000, 2, 1<<22, 1<<21)})
	for _, paths := range [][]string{{dir}, in(dir, name)} {
		b, err := Open(Source{Paths: paths})
		if err != nil || b.Kind != WAV || b.Originals[0].Name != name || b.Channels[1][0].Taps[0] != .25 {
			t.Errorf("%+v, %v", b, err)
		}
	}
	dir = folder(t, map[string][]byte{"x L.IRS": wav(48000, .5), "x R.irs": wav(48000, .25), "no.irs": []byte("hello")})
	if b, err := Open(Source{Paths: in(dir, "x R.irs", "x L.IRS")}); err != nil || b.Sides[0] != "x L.IRS" || b.Name != "x" {
		t.Errorf("%+v, %v", b, err)
	}
	if _, err := Open(Source{Paths: in(dir, "no.irs")}); err == nil || !strings.Contains(err.Error(), "not a WAV") {
		t.Error(err)
	}
}

// A results folder of AutoEq: three texts and two WAV files for one headphone.
func TestFolderWithSeveralCorrections(t *testing.T) {
	eq := []byte("Preamp: -3 dB\nFilter 1: ON PK Fc 31 Hz Gain 1 dB Q 1.41\n")
	stereo := func(rate int) []byte { return pcm24(rate, 2, 1<<22, 1<<22) }
	results := map[string][]byte{"HD 600 ParametricEQ.txt": eq, "HD 600 FixedBandEQ.txt": eq, "HD 600 GraphicEQ.txt": []byte("GraphicEQ: 20 0; 100 1"),
		"HD 600 minimum phase 44100Hz.wav": stereo(44100), "HD 600 minimum phase 48000Hz.wav": stereo(48000), "README.md": []byte("x"), "HD 600.csv": []byte("frequency,raw"), "notes.txt": []byte("x")}
	for rate, fits := range map[int]string{48000: "48000Hz.wav (48 kHz, the rate of your system)", 44100: "44100Hz.wav (44.1 kHz, the rate of your system)", 0: "48000Hz.wav (48 kHz)"} {
		_, err := Open(Source{Paths: []string{folder(t, results)}, Rate: rate})
		if err == nil {
			t.Fatal("chooses by itself")
		}
		for _, want := range []string{"5 corrections", "Choose one", "HD 600 ParametricEQ.txt (every rate)", "HD 600 FixedBandEQ.txt (every rate)", "HD 600 GraphicEQ.txt (every rate)", "HD 600 minimum phase 44100Hz.wav (44.1 kHz", fits} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%d: %q does not say %q", rate, err, want)
			}
		}
		if strings.Contains(err.Error(), "notes") || strings.Contains(err.Error(), "csv") || rate == 0 && strings.Contains(err.Error(), "your system") {
			t.Errorf("%d: says too much: %q", rate, err)
		}
	}
	// Two stereo files are two corrections, not a left and a right one.
	two := folder(t, map[string][]byte{"a 44100Hz.wav": stereo(44100), "a 48000Hz.wav": stereo(48000)})
	for _, paths := range [][]string{{two}, in(two, "a 44100Hz.wav", "a 48000Hz.wav")} {
		if _, err := Open(Source{Paths: paths, Rate: 48000}); err == nil || !strings.Contains(err.Error(), "2 corrections") {
			t.Error(err)
		}
	}
	// One text and a WAV file that it does not use.
	if _, err := Open(Source{Paths: []string{folder(t, map[string][]byte{"eq.txt": eq, "x.wav": stereo(48000)})}}); err == nil || !strings.Contains(err.Error(), "2 corrections") {
		t.Error(err)
	}
	many := map[string][]byte{}
	for i := range 500 {
		many[fmt.Sprintf("%d.wav", i)] = stereo(48000)
	}
	if _, err := Open(Source{Paths: []string{folder(t, many)}}); err == nil || !strings.Contains(err.Error(), "500 corrections") || len(err.Error()) > 1000 {
		t.Error(err)
	}
}

// A file name can hold anything, also commands for a terminal.
func TestWildNamesAreShownClean(t *testing.T) {
	one, two := "one\x1b[2J\nError: fake.wav", "two\x07.wav"
	dir := folder(t, map[string][]byte{one: wav(48000, .5), two: wav(48000, .25)})
	for _, left := range []string{two, Clean(two)} {
		b, err := Open(Source{Paths: in(dir, one, two), Left: left})
		if err != nil || b.Sides[0] != two || b.Channels[0][0].Taps[0] != .25 {
			t.Errorf("%q as the answer: %+v, %v", left, b, err)
		}
	}
	bad := folder(t, map[string][]byte{"x\x1b[2J": nil, "a\x1b.wav": []byte("hello"), "b\x1b L.wav": wav(48000, 1), "c\x1b.csv": nil, "d\x1b.exe": nil, "e\x1b\n.txt": []byte("Convolution: f\x1b.wav"), "g\x1b.wav": wav(44100, 1), "h\x1b.wav": pcm24(48000, 2, 1<<22, 1<<22)})
	for _, names := range [][]string{{"a\x1b.wav"}, {"b\x1b L.wav"}, {"c\x1b.csv"}, {"d\x1b.exe"}, {"e\x1b\n.txt"}, {"b\x1b L.wav", "h\x1b.wav"}, {"g\x1b.wav", "g\x1b.wav"}, {"none\x1b.wav"}} {
		if _, err := Open(Source{Paths: in(bad, names...)}); err == nil || strings.ContainsAny(err.Error(), "\x1b\n\x07") {
			t.Errorf("%q: %q", names, err)
		}
	}
	if _, err := Open(Source{Paths: in(dir, one, two), Left: "x\x1b"}); err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("%q", err)
	}
	b, err := Open(Source{Paths: in(bad, "h\x1b.wav")})
	if err != nil || b.Name != "h" {
		t.Errorf("%+v, %v", b, err)
	}
}
