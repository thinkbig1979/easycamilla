package library

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"easycamilla/internal/importer"
)

func export(t *testing.T, gain float32) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Laptop desk")
	var b bytes.Buffer
	b.WriteString("RIFF\x28\x00\x00\x00WAVEfmt ")
	for _, x := range []any{uint32(16), uint16(3), uint16(1), uint32(48000), uint32(192000), uint16(4), uint16(32)} {
		binary.Write(&b, binary.LittleEndian, x)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(4))
	binary.Write(&b, binary.LittleEndian, gain)
	yml := "filters:\n  a:\n    type: Conv\n    parameters:\n      type: Wav\n      filename: a b.wav\npipeline:\n  - type: Filter\n    channels: [0, 1]\n    names: [a]\n"
	put(t, filepath.Join(dir, "r.yml"), []byte(yml))
	put(t, filepath.Join(dir, "a b.wav"), b.Bytes())
	return dir
}

func from(paths ...string) importer.Source { return importer.Source{Paths: paths} }

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T) *Library {
	t.Helper()
	l, err := Open(filepath.Join(t.TempDir(), "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func gain(t *testing.T, l *Library, id string, version int) float64 {
	t.Helper()
	p, _, err := l.Load(id, version)
	if err != nil {
		t.Fatal(err)
	}
	return p.Channels[1][0].Taps[0]
}

func TestVersions(t *testing.T) {
	l, src := open(t), export(t, .5)
	e, err := l.Import(from(src), "")
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "laptop-desk" || e.Name != "Laptop desk" || e.Current != 1 {
		t.Fatalf("%+v", e)
	}
	if err := os.RemoveAll(src); err != nil { // the copy must not need the original
		t.Fatal(err)
	}
	if e, err = l.Reimport(e.ID, from(export(t, .25))); err != nil || e.Current != 2 {
		t.Fatal(e, err)
	}
	if a, b := gain(t, l, e.ID, 0), gain(t, l, e.ID, 1); a != .25 || b != .5 {
		t.Errorf("current %v, version 1 %v", a, b)
	}
	if _, err := l.Use(e.ID, 1); err != nil || gain(t, l, e.ID, 0) != .5 {
		t.Error("version 1 is not current", err)
	}
	if _, err := l.Use(e.ID, 3); err == nil {
		t.Error("unknown version accepted")
	}
	// A failed reimport changes nothing.
	if _, err := l.Reimport(e.ID, from(t.TempDir())); err == nil {
		t.Error("empty folder accepted")
	}
	if got, _ := l.Find("LAPTOP desk"); got.Current != 1 || len(got.Versions) != 2 {
		t.Errorf("%+v", got)
	}
}

func TestSameNameGetsItsOwnProfile(t *testing.T) {
	l := open(t)
	a, err1 := l.Import(from(export(t, .5)), "Desk / left")
	b, err2 := l.Import(from(export(t, .25)), "Desk / left")
	if err1 != nil || err2 != nil || a.ID != "desk-left" || b.ID != "desk-left-2" {
		t.Fatal(a.ID, b.ID, err1, err2)
	}
	if _, err := l.Find("Desk / left"); err == nil {
		t.Error("ambiguous name accepted")
	}
	if err := l.Rename(b.ID, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := l.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := l.List(); err != nil || len(list) != 1 || list[0].Name != "Other" {
		t.Error(list, err)
	}
}

func TestLoadRefusesChangedFiles(t *testing.T) {
	l := open(t)
	e, err := l.Import(from(export(t, .5)), "")
	if err != nil {
		t.Fatal(err)
	}
	wav := filepath.Join(l.dir, e.ID, "v1", "a b.wav")
	b, _ := os.ReadFile(wav)
	b[len(b)-1] ^= 1
	put(t, wav, b)
	if _, _, err := l.Load(e.ID, 0); err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Error(err)
	}
}

func TestPathsCannotLeaveTheLibrary(t *testing.T) {
	l := open(t)
	for _, id := range []string{"", ".", "..", "../x", "a/b", "/etc"} {
		if err := l.Remove(id); err == nil {
			t.Errorf("removed %q", id)
		}
	}
	src := export(t, .5)
	yml, _ := os.ReadFile(filepath.Join(src, "r.yml"))
	put(t, filepath.Join(src, "r.yml"), bytes.Replace(yml, []byte("a b.wav"), []byte("../a b.wav"), 1))
	if err := os.Rename(filepath.Join(src, "a b.wav"), filepath.Join(filepath.Dir(src), "a b.wav")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Import(from(src), "x"); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Error(err)
	}
	if list, _ := l.List(); len(list) != 0 {
		t.Error("a failed import left a profile behind")
	}
}

// wavs are two mono filters, without a .yml.
func wavs(t *testing.T, left, right string) string {
	t.Helper()
	dir := export(t, .5)
	b, _ := os.ReadFile(filepath.Join(dir, "a b.wav"))
	put(t, filepath.Join(dir, left), b)
	b = bytes.Clone(b)
	copy(b[len(b)-4:], []byte{0, 0, 0x80, 0x3e}) // .25
	put(t, filepath.Join(dir, right), b)
	for _, name := range []string{"r.yml", "a b.wav"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestWavsWithoutYml(t *testing.T) {
	l, src := open(t), wavs(t, "x L.wav", "x R.wav")
	before, _ := os.ReadFile(filepath.Join(src, "x R.wav"))
	e, err := l.Import(from(src), "")
	if err != nil {
		t.Fatal(err)
	}
	if v := e.Versions[0]; e.Name != "Laptop desk" || v.Kind != importer.WAV || v.Rate != 48000 || v.Channels != 2 {
		t.Errorf("%+v", e)
	}
	if got := gain(t, l, e.ID, 0); got != .25 {
		t.Errorf("right is %v", got)
	}
	// The original is there as it was, and guarded too.
	copied := filepath.Join(l.dir, e.ID, "v1", "original", "x R.wav")
	if b, err := os.ReadFile(copied); err != nil || !bytes.Equal(b, before) {
		t.Error("the original is not in the library", err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "x R.wav")); err != nil || !bytes.Equal(b, before) {
		t.Error("the file of the user has changed", err)
	}
	for _, name := range []string{"original/x R.wav", "48000/filter FR.wav", "48000/filters.yml"} {
		path := filepath.Join(l.dir, e.ID, "v1", name)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		put(t, path, append(bytes.Clone(b), '\n'))
		if _, _, err := l.Load(e.ID, 0); err == nil || !strings.Contains(err.Error(), "has changed") {
			t.Errorf("%s: %v", name, err)
		}
		put(t, path, b)
	}
}

func TestUnclearSidesAreNotImported(t *testing.T) {
	l, src := open(t), wavs(t, "one.wav", "two.wav")
	if _, err := l.Import(from(src), ""); !errors.Is(err, importer.ErrSides) {
		t.Fatal(err)
	}
	if list, _ := l.List(); len(list) != 0 {
		t.Error("left a profile behind")
	}
	answered := from(src)
	answered.Left = "two.wav"
	e, err := l.Import(answered, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := gain(t, l, e.ID, 0); got != .5 { // one.wav is right
		t.Errorf("right is %v", got)
	}
	if _, err := l.Reimport(e.ID, from(src)); !errors.Is(err, importer.ErrSides) {
		t.Error(err)
	}
	if e, err = l.Reimport(e.ID, from(export(t, .125))); err != nil || e.Current != 2 || gain(t, l, e.ID, 0) != .125 || e.Versions[1].Kind != importer.Cavern {
		t.Error("a Cavern export as the next version", e, err)
	}
}

// profile.json as version 0.1.0 wrote it, without a kind.
func TestLibraryOfVersion01(t *testing.T) {
	l := open(t)
	e, err := l.Import(from(export(t, .5)), "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.dir, e.ID, "profile.json")
	b, _ := os.ReadFile(path)
	for _, word := range []string{"kind", "original", "made"} {
		if strings.Contains(string(b), word) {
			t.Errorf("a Cavern export is stored in another way than before: %s", b)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(l.dir, e.ID, "v1"))
	if len(entries) != 2 || entries[0].Name() != "a b.wav" || entries[1].Name() != "r.yml" {
		t.Error(entries)
	}
}

func TestOneFilterIsNotImportedWithoutAnAnswer(t *testing.T) {
	l, src := open(t), wavs(t, "one.wav", "two.wav")
	one := from(filepath.Join(src, "one.wav"))
	if _, err := l.Import(one, ""); !errors.Is(err, importer.ErrBoth) {
		t.Fatal(err)
	}
	one.Both = true
	if e, err := l.Import(one, ""); err != nil || gain(t, l, e.ID, 0) != .5 {
		t.Error(e, err)
	}
}

func textFile(t *testing.T, s string) importer.Source {
	t.Helper()
	path := filepath.Join(t.TempDir(), "eq.txt")
	put(t, path, []byte(s))
	return importer.Source{Paths: []string{path}, Rate: 48000}
}

// A text file works at every rate. The filters are made when they are needed.
func TestTextAtAnotherRate(t *testing.T) {
	l := open(t)
	src := textFile(t, "Delay: 1 ms\nFilter: ON PK Fc 100 Hz Gain -6 dB Q 2\n")
	e, err := l.Import(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if v := e.Versions[0]; e.Name != "eq" || v.Kind != importer.Text || v.Rate != 48000 || v.Converted() != nil {
		t.Errorf("%+v", v)
	}
	if err := os.Remove(src.Paths[0]); err != nil { // not needed any more
		t.Fatal(err)
	}
	for _, rate := range []int{96000, 44100, 96000, 48000, 0} {
		p, _, err := l.LoadAt(e.ID, 0, rate)
		if err != nil {
			t.Fatal(err)
		}
		want := rate
		if rate == 0 {
			want = 48000
		}
		direct, err := importer.Open(importer.Source{Paths: []string{filepath.Join(l.dir, e.ID, "v1", "original", "eq.txt")}, Rate: want})
		if err != nil {
			t.Fatal(err)
		}
		if p.Rate != want || p.Name != "eq" || !slices.Equal(p.Channels[1][0].Taps, direct.Channels[1][0].Taps) || p.Channels[1][1].Delay != direct.Channels[1][1].Delay {
			t.Errorf("%d: %d Hz, delay %v", rate, p.Rate, p.Channels[1][1].Delay)
		}
	}
	if e, _ = l.Find(e.ID); len(e.Versions) != 1 || len(e.Versions[0].Rates) != 3 || e.Versions[0].Rate != 48000 {
		t.Errorf("%+v", e)
	}
	// Made files are guarded as well.
	path := filepath.Join(l.dir, e.ID, "v1", "96000", "filter FL.wav")
	b, _ := os.ReadFile(path)
	b[len(b)-1] ^= 1
	put(t, path, b)
	if _, _, err := l.LoadAt(e.ID, 0, 96000); err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Error(err)
	}
}

// Every kind is converted, also one that version 0.1.0 stored. At its own rate
// nothing changes.
func TestEveryKindIsConverted(t *testing.T) {
	l := open(t)
	for _, src := range []importer.Source{from(export(t, .5)), from(wavs(t, "x L.wav", "x R.wav"))} {
		e, err := l.Import(src, "")
		if err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(filepath.Join(l.dir, e.ID, "profile.json"))
		own, _, err := l.LoadAt(e.ID, 0, 48000)
		if err != nil || own.Rate != 48000 {
			t.Fatal(own, err)
		}
		if after, _ := os.ReadFile(filepath.Join(l.dir, e.ID, "profile.json")); !bytes.Equal(before, after) {
			t.Errorf("its own rate changes the profile: %s", after)
		}
		for _, rate := range []int{96000, 44100, 96000} {
			p, _, err := l.LoadAt(e.ID, 0, rate)
			if err != nil {
				t.Fatal(err)
			}
			want, err := importer.Convert(own, rate)
			if err != nil || p.Rate != rate || !slices.Equal(p.Channels[1][0].Taps, want.Channels[1][0].Taps) {
				t.Errorf("%d: %d Hz, %v", rate, p.Rate, err)
			}
		}
		if again, _, err := l.Load(e.ID, 0); err != nil || again.File != own.File || !slices.Equal(again.Channels[1][0].Taps, own.Channels[1][0].Taps) {
			t.Error("the first one has changed", err)
		}
	}
}

// What we converted is guarded as well as the original.
func TestChangedConversionIsRefused(t *testing.T) {
	for folder, src := range map[string]importer.Source{"converted-96000": from(export(t, .5)), "96000": from(wavs(t, "x L.wav", "x R.wav"))} {
		l := open(t)
		e, err := l.Import(src, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := l.LoadAt(e.ID, 0, 96000); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"filter FL.wav", "filters.yml"} {
			path := filepath.Join(l.dir, e.ID, "v1", folder, name)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			put(t, path, append(bytes.Clone(b), '\n'))
			if _, _, err := l.LoadAt(e.ID, 0, 96000); err == nil || !strings.Contains(err.Error(), "has changed") {
				t.Errorf("%s/%s: %v", folder, name, err)
			}
			put(t, path, b)
		}
	}
}

// An export can have a folder with the name of one of ours.
func TestConversionNeverTouchesTheExport(t *testing.T) {
	l, src := open(t), export(t, .5)
	wav, _ := os.ReadFile(filepath.Join(src, "a b.wav"))
	for _, name := range []string{"converted-96000", "converted-96000-2", ".new-1"} {
		put(t, filepath.Join(src, name, "a.wav"), wav)
	}
	put(t, filepath.Join(src, "r.yml"), []byte("filters:\n  a: {type: Conv, parameters: {type: Wav, filename: converted-96000/a.wav}}\n  b: {type: Conv, parameters: {type: Wav, filename: .new-1/a.wav}}\n  c: {type: Conv, parameters: {type: Wav, filename: converted-96000-2/a.wav}}\npipeline:\n  - {type: Filter, channels: [0, 1], names: [a, b, c]}\n"))
	e, err := l.Import(from(src), "")
	if err != nil {
		t.Fatal(err)
	}
	if p, _, err := l.LoadAt(e.ID, 0, 96000); err != nil || p.Rate != 96000 {
		t.Fatal(err)
	}
	if p, _, err := l.LoadAt(e.ID, 0, 48000); err != nil || p.Channels[0][0].Taps[0] != .5 {
		t.Errorf("the export is damaged: %v", err)
	}
	if p, _, err := l.LoadAt(e.ID, 0, 96000); err != nil || p.Rate != 96000 {
		t.Error("the second time", err)
	}
}

// A failure halfway leaves the profile as it was.
func TestFailedMakingChangesNothing(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write everywhere")
	}
	l := open(t)
	e, err := l.Import(textFile(t, "Filter: ON PK Fc 23000 Hz Gain -6 dB Q 2\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(l.dir, e.ID)
	list := func() (names []string) {
		_ = filepath.WalkDir(dir, func(path string, _ os.DirEntry, _ error) error { names = append(names, path); return nil })
		b, _ := os.ReadFile(filepath.Join(dir, "profile.json"))
		return append(names, string(b))
	}
	before := list()
	if _, _, err := l.LoadAt(e.ID, 0, 44100); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("23 kHz at a rate of 44.1 kHz: %v", err)
	}
	// profile.json cannot be written, after the filters were.
	for _, locked := range []string{dir, filepath.Join(dir, "v1")} {
		if err := os.Chmod(locked, 0o555); err != nil {
			t.Fatal(err)
		}
		if _, _, err := l.LoadAt(e.ID, 0, 96000); err == nil {
			t.Errorf("%s is read-only, and no error", locked)
		}
		if err := os.Chmod(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if after := list(); !slices.Equal(before, after) {
			t.Errorf("before %q\nafter  %q", before, after)
		}
	}
	if p, _, err := l.LoadAt(e.ID, 0, 96000); err != nil || p.Rate != 96000 {
		t.Error("the next attempt", err)
	}
}

// Two processes can need the same rate at the same time.
func TestMakingTwiceAtOnce(t *testing.T) {
	l := open(t)
	e, err := l.Import(textFile(t, "Filter: ON PK Fc 30 Hz Gain -6 dB Q 5\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error)
	for i := range 8 {
		go func() {
			p, _, err := l.LoadAt(e.ID, 0, []int{44100, 96000}[i%2])
			if err == nil && p.Rate != []int{44100, 96000}[i%2] {
				err = errors.New("wrong rate")
			}
			errs <- err
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if e, _ = l.Find(e.ID); len(e.Versions[0].Rates) != 3 {
		t.Errorf("%+v", e.Versions[0].Rates)
	}
}

// The answer about left and right must hold when the filters are made again
// for another rate: also after a restart, and if the names say the opposite.
func TestTextPairAtAnotherRate(t *testing.T) {
	for _, c := range []struct{ one, two, left string }{
		{"a.txt", "b.txt", "b.txt"},                  // names that say nothing
		{"x left.txt", "x right.txt", "x right.txt"}, // names that say the opposite
		{"x right.txt", "x left.txt", ""},            // clear names, given the other way around
	} {
		l := open(t)
		dir := t.TempDir()
		// The left file has -20 dB, and both include the same file with -1 dB.
		left := c.left
		if left == "" {
			left = "x left.txt"
		}
		for _, name := range []string{c.one, c.two} {
			s := "Preamp: -3 dB\nInclude: both.txt\n"
			if name == left {
				s = "Preamp: -20 dB\nInclude: both.txt\n"
			}
			put(t, filepath.Join(dir, name), []byte(s))
		}
		put(t, filepath.Join(dir, "both.txt"), []byte("Preamp: -1 dB\n"))
		src := importer.Source{Paths: []string{filepath.Join(dir, c.one), filepath.Join(dir, c.two)}, Left: c.left, Rate: 48000}
		if c.one == "a.txt" {
			if _, err := l.Import(importer.Source{Paths: src.Paths}, ""); !errors.Is(err, importer.ErrSides) {
				t.Errorf("imports without an answer: %v", err)
			}
		}
		e, err := l.Import(src, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(dir); err != nil { // the library has all it needs
			t.Fatal(err)
		}
		for _, rate := range []int{48000, 96000, 44100, 96000} {
			again, err := Open(l.dir) // as after a restart
			if err != nil {
				t.Fatal(err)
			}
			p, _, err := again.LoadAt(e.ID, 0, rate)
			if err != nil {
				t.Fatal(err)
			}
			a, b := 20*math.Log10(p.Channels[0][0].Taps[0]), 20*math.Log10(p.Channels[1][0].Taps[0])
			if p.Rate != rate || math.Abs(a+21) > 1e-9 || math.Abs(b+4) > 1e-9 {
				t.Errorf("%+v at %d Hz: %.2f dB left and %.2f dB right, want -21 and -4", c, rate, a, b)
			}
		}
	}
}

// A file that includes others is made again from the copies of all of them.
func TestIncludeAtAnotherRate(t *testing.T) {
	l, dir := open(t), t.TempDir()
	put(t, filepath.Join(dir, "main.txt"), []byte("Channel: L\nInclude: left.txt\nChannel: R\nInclude: sub\\right.txt\n"))
	put(t, filepath.Join(dir, "left.txt"), []byte("Preamp: -20 dB\n"))
	put(t, filepath.Join(dir, "sub", "right.txt"), []byte("Preamp: -4 dB\n"))
	e, err := l.Import(from(filepath.Join(dir, "main.txt")), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	p, _, err := l.LoadAt(e.ID, 0, 96000)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := p.Channels[0][0].Taps[0], p.Channels[1][0].Taps[0]; p.Rate != 96000 || math.Abs(a-.1) > 1e-9 || math.Abs(20*math.Log10(b)+4) > 1e-9 {
		t.Errorf("%v and %v", a, b)
	}
	path := filepath.Join(l.dir, e.ID, "v1", "original", "sub", "right.txt")
	put(t, path, []byte("Preamp: 40 dB\n"))
	if _, _, err := l.LoadAt(e.ID, 0, 44100); err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Error(err)
	}
}

// profile.json cannot hold such a name, so the profile could not be loaded.
func TestNameInAnOldEncoding(t *testing.T) {
	l, src := open(t), wavs(t, "caf\xe9 L.wav", "caf\xe9 R.wav")
	if _, err := l.Import(from(src), "x"); err == nil || !strings.Contains(err.Error(), "Rename") {
		t.Error(err)
	}
	if list, _ := l.List(); len(list) != 0 {
		t.Error("left a profile behind")
	}
}
