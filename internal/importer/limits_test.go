package importer

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// yml is an export that uses these WAV files one after the other, on both sides.
func yml(names ...string) []byte {
	s, used := "filters:\n", ""
	for i, n := range names {
		s += fmt.Sprintf("  f%d:\n    type: Conv\n    parameters: {type: Wav, filename: %q}\n", i, n)
		used += fmt.Sprintf("f%d, ", i)
	}
	return []byte(s + "pipeline:\n  - {type: Filter, channels: [0, 1], names: [" + used + "]}\n")
}

// within fails if an import waits for something that never comes.
func within(t *testing.T, paths ...string) (*Bundle, error) {
	t.Helper()
	type result struct {
		b   *Bundle
		err error
	}
	done := make(chan result, 1)
	go func() { b, err := Open(Source{Paths: paths, Rate: 48000}); done <- result{b, err} }()
	select {
	case r := <-done:
		return r.b, r.err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: hangs", paths)
		return nil, nil
	}
}

// big is a WAV file with one sample, and a part that nobody reads.
func big(size int) []byte {
	b := wav(48000, 1)
	b = append(b, "junk"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(size-len(b)-4))
	return append(b, make([]byte, size-len(b))...)
}

// A .yml can come from anywhere too.
func TestExportHasLimits(t *testing.T) {
	long := make([]float32, maxSeconds*48000*2/3)
	long[0] = 1
	outside := folder(t, map[string][]byte{"secret.wav": wav(48000, 1)})
	for name, c := range map[string]struct {
		files map[string][]byte
		want  string
	}{
		"a device":              {map[string][]byte{"r.yml": yml("/dev/zero")}, "/dev/zero by its full path"},
		"a pipe":                {map[string][]byte{"r.yml": yml("pipe.wav")}, "pipe.wav is not a file"},
		"a link to a device":    {map[string][]byte{"r.yml": yml("zero.wav")}, "zero.wav is outside the folder of the export: it is a link that leads out of it, or that has a full path. Put the file itself in the folder"},
		"a link to another one": {map[string][]byte{"r.yml": yml("link.wav")}, "link.wav is outside the folder"},
		"above the folder":      {map[string][]byte{"r.yml": yml("../x.wav")}, "../x.wav is outside the folder"},
		"too large":             {map[string][]byte{"r.yml": yml("a.wav"), "a.wav": big(maxWavBytes + 1)}, "a.wav is too large"},
		"together too large":    {map[string][]byte{"r.yml": yml("a.wav", "b.wav"), "a.wav": big(maxWavBytes / 2), "b.wav": big(maxWavBytes/2 + 1)}, "together, the files are larger than 64 MB"},
		"too long":              {map[string][]byte{"r.yml": yml("a.wav"), "a.wav": wav(48000, append(slices.Clone(long), long...)...)}, "8.0 seconds"},
		"together too long":     {map[string][]byte{"r.yml": yml("a.wav", "a.wav"), "a.wav": wav(48000, long...)}, "8.0 seconds"},
		"a huge .yml":           {map[string][]byte{"r.yml": append(yml("a.wav"), bytes.Repeat([]byte("# x\n"), maxTextBytes/4)...)}, "r.yml is too large"},
		"too many filters":      {map[string][]byte{"r.yml": yml(slices.Repeat([]string{"a.wav"}, maxFilters+1)...), "a.wav": wav(48000, 1)}, "more than 100 filters"},
		"fine":                  {map[string][]byte{"r.yml": yml("sub/a.wav", "inside.wav"), "sub/a.wav": wav(48000, .5), "b.wav": wav(48000, 1)}, ""},
	} {
		dir := folder(t, c.files)
		_ = syscall.Mkfifo(filepath.Join(dir, "pipe.wav"), 0o600)
		for from, to := range map[string]string{"zero.wav": "/dev/zero", "link.wav": filepath.Join(outside, "secret.wav"), "inside.wav": "b.wav"} {
			if err := os.Symlink(to, filepath.Join(dir, from)); err != nil {
				t.Fatal(err)
			}
		}
		b, err := within(t, dir)
		if c.want == "" && (err != nil || !slices.Equal(names(b), []string{"r.yml", "sub/a.wav", "inside.wav"})) || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
	pipe := filepath.Join(t.TempDir(), "r.yml")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := within(t, pipe); err == nil || !strings.Contains(err.Error(), "r.yml is not a file") {
		t.Error(err)
	}
}

// One limit for all files of an import together.
func TestFilesTogetherHaveALimit(t *testing.T) {
	half := big(maxWavBytes/2 + 1)
	dir := folder(t, map[string][]byte{"x L.wav": half, "x R.wav": half, "eq.txt": []byte("Convolution: x L.wav\nConvolution: x R.wav\n")})
	for _, paths := range [][]string{in(dir, "x L.wav", "x R.wav"), in(dir, "eq.txt")} {
		if _, err := Open(Source{Paths: paths}); err == nil || !strings.Contains(err.Error(), "together, the files are larger than 64 MB") {
			t.Errorf("%v: %v", paths, err)
		}
	}
}

// A file with filters that is not used must not look as if it is.
func TestUnusedFilesAreNamed(t *testing.T) {
	ok, eq := wav(48000, 1), []byte(peak)
	pair := func(name string, text []byte) map[string][]byte {
		return map[string][]byte{"x L.wav": ok, "x R.wav": ok, name: text}
	}
	wide := []byte{}
	for _, c := range peak {
		wide = append(wide, byte(c), 0)
	}
	for name, c := range map[string]struct {
		files map[string][]byte
		want  []string
	}{
		"switched off":          {pair("eq.txt", []byte("# "+peak)), []string{"eq.txt: all its filters are switched off"}},
		"too large":             {pair("eq.txt", append(slices.Clone(eq), make([]byte, maxTextBytes)...)), []string{"eq.txt is too large, the limit is 4 MB"}},
		"not text":              {pair("eq.txt", []byte("a\x00\x00\x00b")), []string{"eq.txt: this is not a text file"}},
		"a readme":              {pair("readme.txt", []byte("Hello: you")), nil},
		"two texts":             {map[string][]byte{"a.txt": eq, "b.txt": []byte("# " + peak)}, []string{"b.txt: all its filters are switched off"}},
		"next to an export":     {map[string][]byte{"r.yml": yml("a.wav"), "a.wav": ok, "b.wav": ok, "eq.txt": eq, "off.txt": []byte("#" + peak)}, []string{"b.wav: r.yml does not use it", "eq.txt: r.yml goes first", "off.txt: all its filters are switched off"}},
		"an export with a text": {map[string][]byte{"r.yml": yml("a.wav"), "a.wav": ok, "readme.txt": []byte("x")}, nil},
	} {
		b, err := Open(Source{Paths: []string{folder(t, c.files)}})
		if err != nil || !slices.Equal(b.Unused, c.want) {
			t.Errorf("%s: %q, %v, want %q", name, b.Unused, err, c.want)
		}
	}
	// The user gave one file, so the rest of the folder is not theirs to miss.
	dir := folder(t, map[string][]byte{"a.txt": eq, "b.txt": []byte("# " + peak)})
	if b, err := Open(Source{Paths: in(dir, "a.txt")}); err != nil || b.Unused != nil {
		t.Errorf("%+v, %v", b, err)
	}
	// UTF-16 without a mark, which is certain with so many zeros.
	for _, raw := range [][]byte{wide, append([]byte{0}, wide[:len(wide)-1]...)} {
		if b, err := Open(Source{Paths: in(folder(t, map[string][]byte{"eq.txt": raw}), "eq.txt")}); err != nil || b.Facts[0] != "Both sides: 1 filter" {
			t.Errorf("UTF-16 without a mark: %v", err)
		}
	}
	if _, err := Open(Source{Paths: []string{folder(t, pair("eq.txt", wide))}}); err == nil || !strings.Contains(err.Error(), "corrections here") {
		t.Errorf("a text in UTF-16 next to WAV files: %v", err)
	}
}

func TestNotesOfTheReview(t *testing.T) {
	note := func(s, want string) {
		t.Helper()
		if b := mustText(t, 48000, s); !slices.Contains(b.Facts, want) {
			t.Errorf("%q: %q, want %q", s, b.Facts, want)
		}
	}
	// L1, L3
	note("\nFilter: ON PK Fc 20.125 Hz Gain -3 dB Q 1", "Line 2: 20.125 Hz is read as 20125 Hz")
	note("Filter: ON PK Fc 1.250 Hz Gain -3 dB Q 1\nFilter: ON PK Fc 2.500 Hz Gain -3 dB Q 1", "Line 1: 1.250 Hz is read as 1250 Hz, and 1 more like it")
	note("Delay: 480 samples\nPreamp: -1 dB", "Line 1: a delay in samples lasts another time at another sample rate")
	if b := mustText(t, 48000, "Delay: 1 ms\nFilter: ON PK Fc 20.12 Hz Gain -3 dB Q 1"); len(b.Facts) != 1 || !b.AnyRate {
		t.Errorf("%q", b.Facts)
	}
	if b := mustText(t, 48000, "Delay: 480 samples"); b.AnyRate {
		t.Error("a delay in samples is called the same at every rate")
	}
	// L7
	for _, s := range []string{"Preamp: -6 db", "Preamp: -6DB", "Filter: ON PK Fc 100 hz Gain -6 db BW oct 1", "Filter: ON LSC 6 DB Fc 100HZ Gain -6dB", "Delay: 1 MS", "Delay: 3 Samples"} {
		mustText(t, 48000, s)
	}
	// L8: filters that are off, but not the empty ones of Room EQ Wizard.
	if b := mustText(t, 48000, "Preamp: 1 dB\nFilter 2: OFF PK Fc 100 Hz Gain -3 dB Q 1\nFilter 3: ON None"); !slices.Equal(b.Ignored, []string{"Line 2, switched off: Filter 2: OFF PK Fc 100 Hz Gain -3 dB Q 1"}) {
		t.Errorf("%q", b.Ignored)
	}
	up, down := "Filter: ON PK Fc 1000 Hz Gain 100 dB Q 0.5\n", "Filter: ON PK Fc 1100 Hz Gain -100 dB Q 0.5\n"
	for s, want := range map[string]string{
		// L4
		strings.Repeat(up, 40) + strings.Repeat(down, 40):         "too much to calculate",
		strings.Repeat(up, 10) + strings.Repeat(down, 10):         "too much to calculate",
		strings.Repeat("GraphicEQ: 20 90; 1000 100\n", 16):        "too loud",
		strings.Repeat("Preamp: 100 dB\n", 400):                   "too loud",
		"Preamp: 60 dB\nFilter: ON LP Fc 20000 Hz\nPreamp: 45 dB": "too loud", // 105 dB
	} {
		if _, err := text(t, 48000, s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.50q: %v, want %q", s, err, want)
		}
	}
	// L9
	if _, err := text(t, 384000, "Delay: 4000 ms\nPreamp: -1 dB"); err == nil || !strings.Contains(err.Error(), "the delay is 1536000 samples at a sample rate of 384 kHz, and the limit is 1000000") {
		t.Error(err)
	}
	p := made(48000, [2]side{{taps: []float64{1}, delay: 900000}, {taps: []float64{1}}})
	if _, err := Convert(p, 96000); err == nil || !strings.Contains(err.Error(), "the limit is 1000000") {
		t.Error(err)
	}
}

func TestMessagesAboutWavs(t *testing.T) {
	long := make([]float32, maxMade+1)
	long[0] = 1
	dir := folder(t, map[string][]byte{"a.wav": wav(192000, long...), "Room L+R.wav": wav(48000, 1), "b L and R.wav": wav(48000, 1)})
	if _, err := Open(Source{Paths: in(dir, "a.wav")}); err == nil || !strings.Contains(err.Error(), "a.wav has 1048577 samples, and the limit is 1048576. That is 5.5 seconds at 192 kHz") {
		t.Error(err)
	}
	for _, name := range []string{"Room L+R.wav", "b L and R.wav"} {
		if b, err := Open(Source{Paths: in(dir, name)}); err != nil || !b.AskBoth {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Names that look the same: the real one counts, and the labels differ.
func TestLookAlikes(t *testing.T) {
	dir := folder(t, map[string][]byte{"a\x01.wav": wav(48000, .5), "a.wav": wav(48000, .25), "a\x02.wav": wav(48000, .125)})
	for left, want := range map[string]float64{"a.wav": .25, "a\x01.wav": .5, "a.wav (1)": .5, "a.wav (2)": .25} {
		b, err := Open(Source{Paths: in(dir, "a\x01.wav", "a.wav"), Left: left})
		if err != nil || b.Channels[0][0].Taps[0] != want {
			t.Errorf("%q: %v", left, err)
		}
	}
	if _, err := Open(Source{Paths: in(dir, "a\x01.wav", "a\x02.wav"), Left: "a.wav"}); err == nil || !strings.Contains(err.Error(), "a.wav (1), a.wav (2)") {
		t.Errorf("an answer that fits both: %v", err)
	}
	x := strings.Repeat("x", 125)
	if got := Labels([]string{x + " links.wav", x + " rechts.wav"}); got[0] == got[1] || !strings.HasSuffix(got[0], " links.wav") || len(got[0]) > 125 {
		t.Errorf("%q", got)
	}
	if got := Labels([]string{"a\x01.wav", "a.wav"}); !slices.Equal(got, []string{"a.wav (1)", "a.wav (2)"}) {
		t.Errorf("%q", got)
	}
}

// The real name goes first. Names of files cannot collide with a label, because
// they end in .wav or .txt. This one is made for it: it is shown without its end,
// as the other one, and its real name is the label of the other one.
func TestRealNameBeforeLabel(t *testing.T) {
	shown := strings.Repeat("x", 60) + "...)" + strings.Repeat(" (1)", 14)
	sides := []string{shown, shown + " (1)"}
	if got := Labels(sides); got[0] != sides[1] {
		t.Fatalf("control: %q", got)
	}
	if swap, _, err := whichIsLeft(sides, sides, sides[1]); err != nil || !swap {
		t.Errorf("the label counts first: %v", err)
	}
}

// An answer to a question that nobody asked is a mistake.
func TestAnswerWithoutAQuestion(t *testing.T) {
	ok := wav(48000, 1)
	dir := folder(t, map[string][]byte{"eq.txt": []byte(peak), "one.wav": ok, "r.yml": yml("one.wav")})
	for _, src := range []Source{{Paths: in(dir, "eq.txt"), Left: "1"}, {Paths: in(dir, "eq.txt"), Both: true}, {Paths: in(dir, "r.yml"), Left: "1"}, {Paths: in(dir, "r.yml"), Both: true}, {Paths: in(dir, "one.wav"), Left: "one.wav"}} {
		if _, err := Open(src); err == nil || !strings.Contains(err.Error(), "nothing to answer") {
			t.Errorf("%+v: %v", src, err)
		}
	}
}

func TestErrorsOfAnExportAreClean(t *testing.T) {
	for _, name := range []string{"a\x1b[31m.wav", "../\x1b[31m/a.wav", "/\x1b[31m/a.wav"} {
		if _, err := Open(Source{Paths: []string{folder(t, map[string][]byte{"r.yml": yml(name)})}}); err == nil || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%q", err)
		}
	}
}
