package importer

import (
	"encoding/json"
	"fmt"
	"math/cmplx"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const peak = "Filter 1: ON PK Fc 1000 Hz Gain -6 dB Q 1\n"

// at returns the gains of both sides in dB at 1 kHz.
func at(b *Bundle) (left, right float64) {
	f := func(ch int) float64 {
		return dB(cmplx.Abs(response(b.Channels[ch][0].Taps, 1000, float64(b.Rate))))
	}
	return f(0), f(1)
}

func near(a, b float64) bool { return a-b < 1e-3 && b-a < 1e-3 }

func files(list ...string) map[string][]byte {
	m := map[string][]byte{}
	for i := 0; i < len(list); i += 2 {
		m[list[i]] = []byte(list[i+1])
	}
	return m
}

func names(b *Bundle) (list []string) {
	for _, o := range b.Originals {
		list = append(list, o.Name)
	}
	return list
}

// Two exports of Room EQ Wizard, one per speaker, against scipy. The order in
// which they are given does not matter.
func TestTwoTextsAgainstScipy(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name         string
		Rate         int
		Freq, Re, Im []float64
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	left, right := "testdata/rew-style left.txt", "testdata/rew-style right.txt"
	checked := 0
	for _, rate := range []int{44100, 48000, 96000, 192000} {
		for _, paths := range [][]string{{left, right}, {right, left}} {
			b, err := Open(Source{Paths: paths, Rate: rate})
			if err != nil {
				t.Fatal(err)
			}
			if b.Kind != Text || b.Ask || !b.AnyRate || b.Name != "rew-style" || !slices.Equal(b.Sides, []string{"rew-style left.txt", "rew-style right.txt"}) {
				t.Errorf("%+v", b)
			}
			if want := []string{"rew-style left.txt: 4 filters", "rew-style right.txt: 3 filters"}; !slices.Equal(b.Facts, want) {
				t.Errorf("%q", b.Facts)
			}
			if !slices.Contains(b.Ignored, "Line 3 of rew-style right.txt: Room EQ V5.31.3") {
				t.Errorf("%q", b.Ignored)
			}
			for _, c := range cases {
				ch := slices.Index([]string{"rew-style left.txt", "rew-style right.txt"}, c.Name)
				if ch < 0 || c.Rate != rate {
					continue
				}
				checked++
				top, worst := 0., 0.
				for i, f := range c.Freq {
					want := complex(c.Re[i], c.Im[i])
					top, worst = max(top, cmplx.Abs(want)), max(worst, cmplx.Abs(response(b.Channels[ch][0].Taps, f, float64(rate))-want))
				}
				if t.Logf("%s, %d Hz: %.1f dB", c.Name, rate, dB(worst/top)); dB(worst/top) > -100 {
					t.Errorf("%s, %d Hz: %.1f dB off", c.Name, rate, dB(worst/top))
				}
			}
		}
	}
	if checked != 16 {
		t.Errorf("%d comparisons", checked)
	}
}

func TestSidesOfTwoTexts(t *testing.T) {
	l, r := "Preamp: -3 dB\n", "Channel: all\nPreamp: -5 dB\n"
	dir := folder(t, files("one.txt", l, "two.txt", r, "x L.txt", l, "x R.txt", r))
	b, err := Open(Source{Paths: in(dir, "one.txt", "two.txt")})
	if err != nil || !b.Ask || len(b.Sides) != 2 {
		t.Fatalf("unclear names: %+v, %v", b, err)
	}
	for _, c := range []struct {
		paths []string
		left  string
		want  [2]float64
	}{
		{in(dir, "one.txt", "two.txt"), "two.txt", [2]float64{-5, -3}},
		{in(dir, "one.txt", "two.txt"), "one.txt", [2]float64{-3, -5}},
		{in(dir, "x R.txt", "x L.txt"), "", [2]float64{-3, -5}},
		{in(dir, "x L.txt", "x R.txt"), "x R.txt", [2]float64{-5, -3}}, // swapped by the user
	} {
		b, err := Open(Source{Paths: c.paths, Left: c.left})
		if err != nil || b.Ask {
			t.Errorf("%v: %+v, %v", c, b, err)
		} else if x, y := flat(t, b, 0), flat(t, b, 1); !near(x, c.want[0]) || !near(y, c.want[1]) {
			t.Errorf("%v: %v and %v", c, x, y)
		}
	}
	for want, src := range map[string]Source{
		"is not one of":     {Paths: in(dir, "one.txt", "two.txt"), Left: "three.txt"},
		"two filters here":  {Paths: in(dir, "x L.txt", "x R.txt"), Both: true},
		"the same name":     {Paths: in(dir, "x L.txt", "x L.txt")},
		"no filter in":      {Paths: in(folder(t, files("x L.txt", "hello", "x R.txt", r)), "x L.txt", "x R.txt")},
		"no filter is swit": {Paths: []string{folder(t, files("x L.txt", "#"+peak, "x R.txt", r))}},
		"line 2 of x R.txt: Channel chooses a speaker": {Paths: in(folder(t, files("x L.txt", l, "x R.txt", "\nChannel: R\n"+r)), "x L.txt", "x R.txt")},
		"line 1 of x R.txt: Copy":                      {Paths: in(folder(t, files("x L.txt", l, "x R.txt", "Copy: L=R")), "x L.txt", "x R.txt")},
		"line 1 of x R.txt: Fc is 30000":               {Paths: in(folder(t, files("x L.txt", l, "x R.txt", "Filter: ON LP Fc 30000 Hz")), "x L.txt", "x R.txt")},
	} {
		if _, err := Open(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

// A file that says in its name that it is for one speaker.
func TestTextForOneSide(t *testing.T) {
	for name, side := range map[string]string{"room left.txt": "left", "room_R.txt": "right"} {
		for _, both := range []bool{false, true} {
			_, err := Open(Source{Paths: in(folder(t, files(name, peak)), name), Both: both})
			if want := name + " is for the " + side + " speaker only. Choose the files for both speakers together"; err == nil || err.Error() != want {
				t.Errorf("%v, want %q", err, want)
			}
		}
		dir := folder(t, files(name, "Channel: L\n"+peak))
		if b, err := Open(Source{Paths: []string{dir}}); err != nil {
			t.Errorf("with a Channel line: %v", err)
		} else if l, r := at(b); !near(l, -6) || !near(r, 0) {
			t.Errorf("%v and %v", l, r)
		}
	}
}

func TestInclude(t *testing.T) {
	all := files("main.txt", "Preamp: -1 dB\nChannel: L\nInclude: left.txt\nChannel: R\nInclude: sub\\right.txt\n",
		"left.txt", "Dated: today\nPreamp: -2 dB\n", "sub/right.txt", "Preamp: -4 dB\nFilter: ON None\n")
	dir := folder(t, all)
	for _, paths := range [][]string{in(dir, "main.txt"), {dir}, in(dir, "left.txt", "main.txt")} {
		b, err := Open(Source{Paths: paths})
		if err != nil {
			t.Errorf("%v: %v", paths, err)
			continue
		}
		if l, r := flat(t, b, 0), flat(t, b, 1); !near(l, -3) || !near(r, -5) {
			t.Errorf("%v and %v", l, r)
		}
		if got := names(b); !slices.Equal(got, []string{"main.txt", "left.txt", "sub/right.txt"}) {
			t.Errorf("originals: %q", got)
		}
		if want := []string{"Left: volume -3 dB, with left.txt", "Right: volume -5 dB, with sub/right.txt"}; !slices.Equal(b.Facts, want) {
			t.Errorf("%q", b.Facts)
		}
		if !slices.Equal(b.Ignored, []string{"Line 1 of left.txt: Dated: today"}) || b.Ask || b.Sides != nil {
			t.Errorf("%q, %+v", b.Ignored, b.Sides)
		}
	}
	for name, c := range map[string]struct {
		files map[string][]byte
		want  [2]float64
	}{
		"the same file twice":              {files("main.txt", "Include: a.txt\nChannel: R\nInclude: a.txt", "a.txt", "Preamp: -2 dB"), [2]float64{-2, -4}},
		"a file in a file":                 {files("main.txt", "Channel: R\nInclude: a.txt", "a.txt", "Include: b.txt\nPreamp: -1 dB", "b.txt", "Preamp: -2 dB"), [2]float64{0, -3}},
		"a channel, and nothing after it":  {files("main.txt", "Include: a.txt\nDated: now\n", "a.txt", "Channel: L\nPreamp: -2 dB"), [2]float64{-2, 0}},
		"a channel, and a new one":         {files("main.txt", "Include: a.txt\nChannel: all\nPreamp: -1 dB", "a.txt", "Channel: L\nPreamp: -2 dB"), [2]float64{-3, -1}},
		"all channels again at its end":    {files("main.txt", "Include: a.txt\nPreamp: -1 dB", "a.txt", "Channel: L\nPreamp: -2 dB\nChannel: all"), [2]float64{-3, -1}},
		"the same channel, for one side":   {files("main.txt", "Channel: L\nInclude: a.txt\nPreamp: -1 dB", "a.txt", "Channel: L\nPreamp: -2 dB"), [2]float64{-3, 0}},
		"with a name as of a folder":       {files("main.txt", "Include: ./x/../a.txt", "a.txt", "Preamp: -2 dB", "x/y", ""), [2]float64{-2, -2}},
		"a name for one side, main file":   {files("main left.txt", "Channel: L\nInclude: a.txt", "a.txt", "Preamp: -2 dB"), [2]float64{-2, 0}},
		"the channel line is in the other": {files("main left.txt", "Include: a.txt", "a.txt", "Channel: L\nPreamp: -2 dB"), [2]float64{-2, 0}},
	} {
		dir := folder(t, c.files)
		main := "main.txt"
		if c.files[main] == nil {
			main = "main left.txt"
		}
		b, err := Open(Source{Paths: in(dir, main)})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if l, r := flat(t, b, 0), flat(t, b, 1); !near(l, c.want[0]) || !near(r, c.want[1]) {
			t.Errorf("%s: %v and %v, want %v", name, l, r, c.want)
		}
	}
}

// The user sees which files were read, also one that does nothing.
func TestIncludedFilesAreShown(t *testing.T) {
	dir := folder(t, files("main.txt", "Include: a.txt\nInclude: none.txt\n", "a.txt", "Include: b.txt", "b.txt", "Include: c.txt\n"+peak, "c.txt", peak, "none.txt", "Channel: L\n# "+peak))
	b, err := Open(Source{Paths: in(dir, "main.txt")})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Facts, []string{"Both sides: 2 filters, with a.txt, b.txt, c.txt"}) {
		t.Errorf("%q", b.Facts)
	}
	if want := []string{"Line 2 of none.txt, switched off by #: " + strings.TrimSpace(peak), "Line 2 of main.txt: Include: none.txt, which has no filter"}; !slices.Equal(b.Ignored, want) {
		t.Errorf("%q", b.Ignored)
	}
	if len(b.Originals) != 5 {
		t.Errorf("%q", names(b))
	}
}

func TestIncludeRefuses(t *testing.T) {
	chain := map[string][]byte{}
	for i := range maxDepth + 1 {
		chain[fmt.Sprintf("%d.txt", i)] = fmt.Appendf(nil, "Include: %d.txt\n", i+1)
	}
	chain[fmt.Sprintf("%d.txt", maxDepth+1)] = []byte("Preamp: -1 dB")
	chain["main.txt"] = chain["0.txt"]
	// Each file includes the next one ten times: a small bomb.
	bomb := files("main.txt", strings.Repeat("Include: a.txt\n", 10), "a.txt", strings.Repeat("Include: b.txt\n", 10), "b.txt", "Preamp: -1 dB")
	half := "x\n" + strings.Repeat("# 0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789\n", 10000)
	for name, c := range map[string]struct {
		files map[string][]byte
		want  string
	}{
		"itself":                   {files("main.txt", "\nInclude: main.txt"), "line 2 of main.txt: main.txt includes itself"},
		"in a circle":              {files("main.txt", "Include: a.txt", "a.txt", "Preamp: 1 dB\nInclude: main.txt"), "line 2 of a.txt: main.txt includes itself, through a.txt"},
		"too deep":                 {chain, "more than 8 files deep"},
		"a bomb":                   {bomb, "more than 32 Include lines"},
		"too much text":            {files("main.txt", "Include: a.txt\nInclude: b.txt", "a.txt", half, "b.txt", half), "line 2 of main.txt: together, the text files are larger than 4 MB"},
		"too many lines":           {files("main.txt", "Include: a.txt\nInclude: a.txt", "a.txt", strings.Repeat("\n", maxLines*3/4)), "line 2 of main.txt: together, the text files have more than 20000 lines"},
		"too many filters":         {files("main.txt", "Include: a.txt\nInclude: a.txt", "a.txt", strings.Repeat(peak, maxFilters*3/4)), "filters for one side"},
		"missing":                  {files("main.txt", "Include: a.txt"), "line 1 of main.txt: a.txt does not exist in the folder of the text file"},
		"no name":                  {files("main.txt", "Include:"), "line 1 of main.txt: the name of the text file is missing"},
		"outside":                  {files("main.txt", "Include: ../a.txt"), "line 1 of main.txt: ../a.txt is outside the folder of the text file"},
		"a full path":              {files("main.txt", `Include: C:\Program Files\config\a.txt`), `a.txt is a full path. Put the file in the folder of the text file, and write the line with only its name`},
		"a full path here":         {files("main.txt", "Include: /etc/passwd"), "is a full path"},
		"not a text file":          {files("main.txt", "Include: id_rsa", "id_rsa", "secret"), "line 1 of main.txt: id_rsa is not a .txt file"},
		"not text":                 {files("main.txt", "Include: a.txt", "a.txt", "a\x00b"), "line 1 of main.txt: a.txt: this is not a text file"},
		"a mistake":                {files("main.txt", "Include: a.txt", "a.txt", "\n\nCopy: L=R"), "line 3 of a.txt: Copy"},
		"a mistake of the main":    {files("main.txt", "Include: a.txt\nCopy: L=R", "a.txt", peak), "line 2 of main.txt: Copy"},
		"a formula":                {files("main.txt", "Include: `a`.txt"), "formulas"},
		"no filter at all":         {files("main.txt", "Include: a.txt", "a.txt", "hello"), "no filter"},
		"Fc too high":              {files("main.txt", "Include: a.txt", "a.txt", "\nFilter: ON LP Fc 30000 Hz"), "line 2 of a.txt: Fc is 30000"},
		"curve too steep":          {files("main.txt", "Include: a.txt", "a.txt", "GraphicEQ: 1000 -60; 1000.001 60"), "line 1 of a.txt: this curve is too steep"},
		"wrong capitals":           {files("main.txt", "include: a.txt", "a.txt", peak), `"Include"`},
		"a channel, then lines":    {files("main.txt", "Include: a.txt\n\nPreamp: -1 dB", "a.txt", "Channel: L\nPreamp: -2 dB"), "line 3 of main.txt: a.txt chooses a channel, and programs can differ in what that does to the lines after it. Put a Channel line before this one"},
		"a channel, then a file":   {files("main.txt", "Include: a.txt\nInclude: b.txt", "a.txt", "Channel: L\nPreamp: -2 dB", "b.txt", peak), "line 2 of main.txt: a.txt chooses a channel"},
		"a channel, and no filter": {files("main.txt", "Include: a.txt\nPreamp: -6 dB", "a.txt", "Channel: L\n# "+peak), "line 2 of main.txt: a.txt chooses a channel"},
		"two files deep":           {files("main.txt", "Include: a.txt\n"+peak, "a.txt", "Include: b.txt", "b.txt", "Channel: R\n"+peak), "line 2 of main.txt: a.txt chooses a channel"},
		"a channel for one side":   {files("main.txt", "Channel: L\nInclude: a.txt", "a.txt", "Channel: all\nPreamp: -2 dB"), "line 1 of a.txt: this file is included for one side, and chooses another channel"},
		"from a folder, a text":    {files("main.txt", "Include: s/a.txt", "s/a.txt", "Include: b.txt", "s/b.txt", peak), "line 1 of s/a.txt: it is not clear from which folder this name counts"},
		"from a folder, a filter":  {files("main.txt", "Include: s/a.txt", "s/a.txt", "Convolution: b.wav", "s/b.wav", string(wav(48000, 1))), "line 1 of s/a.txt: it is not clear from which folder this name counts"},
	} {
		dir := folder(t, c.files)
		if _, err := Open(Source{Paths: in(dir, "main.txt"), Rate: 48000}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

// A link must not reach the rest of the disk, and a pipe must not wait.
func TestIncludeStaysInTheFolder(t *testing.T) {
	outside := folder(t, files("secret.txt", peak))
	dir := folder(t, files("a.txt", "Include: link.txt", "b.txt", "Include: dir/secret.txt", "c.txt", "Include: inside.txt", "real.txt", peak, "d.txt", "Include: again.txt"))
	for from, to := range map[string]string{"link.txt": filepath.Join(outside, "secret.txt"), "dir": outside, "inside.txt": "real.txt", "again.txt": "d.txt"} {
		if err := os.Symlink(to, filepath.Join(dir, from)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"a.txt": "link.txt is outside the folder of the text file: it is a link that leads out of it, or that has a full path. Put the file itself in the folder", "b.txt": "outside the folder", "c.txt": "", "d.txt": "includes itself"} {
		b, err := Open(Source{Paths: in(dir, name)})
		if want == "" && (err != nil || !slices.Equal(names(b), []string{"c.txt", "inside.txt"})) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}

// What is next to what decides which file is the correction.
func TestFolderWithTexts(t *testing.T) {
	join := "Channel: L\nInclude: a left.txt\nChannel: R\nInclude: a right.txt\n"
	ok := string(wav(48000, 1))
	for name, c := range map[string]struct {
		files map[string][]byte
		main  string // the first original
		want  string // error
	}{
		"left and right":             {files("a left.txt", peak, "a right.txt", peak, "readme.txt", "hello"), "a left.txt", ""},
		"and a file that joins them": {files("a left.txt", peak, "a right.txt", peak, "x.txt", join), "x.txt", ""},
		"a file through another one": {files("a.txt", peak, "b.txt", "Include: a.txt", "c.txt", "Include: b.txt"), "c.txt", ""},
		"one is missing":             {files("a left.txt", peak, "x.txt", join), "", "line 4 of x.txt: a right.txt does not exist"},
		"a circle":                   {files("a.txt", "Include: b.txt", "b.txt", "Include: a.txt"), "", "includes itself"},
		"one that is not included":   {files("a left.txt", peak, "a right.txt", peak, "x.txt", join, "y.txt", peak), "", "4 corrections"},
		"two pairs":                  {files("a left.txt", peak, "a right.txt", peak, "b left.txt", peak, "b right.txt", peak), "", "or the files for left and right together"},
		"names that say nothing":     {files("a.txt", peak, "b.txt", peak), "", "2 corrections"},
		"one side only":              {files("a left.txt", peak, "b.txt", peak), "", "2 corrections"},
		"a WAV file that is used":    {files("a left.txt", "Convolution: f.wav", "a right.txt", peak, "f.wav", ok), "a left.txt", ""},
		"a WAV file that is not":     {files("a left.txt", peak, "a right.txt", peak, "f.wav", ok), "", "3 corrections"},
		"notes next to WAV files":    {files("a left.txt", "hello", "a right.txt", "hello", "a L.wav", ok, "a R.wav", ok), "a L.wav", ""},
	} {
		dir := folder(t, c.files)
		b, err := Open(Source{Paths: []string{dir}})
		if c.want != "" {
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want %q", name, err, c.want)
			}
		} else if err != nil || b.Originals[0].Name != c.main || b.Name != filepath.Base(dir) {
			t.Errorf("%s: %+v, %v", name, b, err)
		}
	}
	dir := folder(t, files("a left.txt", peak, "a right.txt", peak))
	if b, err := Open(Source{Paths: in(dir, "a left.txt", "a right.txt")}); err != nil || b.Name != "a" {
		t.Errorf("%+v, %v", b, err)
	}
}

// Files of two folders go to one place in the library. None may replace another.
func TestPairFromTwoFolders(t *testing.T) {
	use := "Include: eq.txt\nConvolution: f.wav\n"
	one, other := string(wav(48000, .5)), string(wav(48000, .25))
	for name, c := range map[string]struct {
		files map[string][]byte
		paths []string
		want  string
	}{
		"the same name":                 {files("l/eq.txt", peak, "r/eq.txt", peak), []string{"l/eq.txt", "r/eq.txt"}, "the same name"},
		"the same text":                 {files("l/a L.txt", use, "l/eq.txt", peak, "l/f.wav", one, "r/a R.txt", use, "r/eq.txt", peak, "r/f.wav", one), []string{"l/a L.txt", "r/a R.txt"}, ""},
		"another text":                  {files("l/a L.txt", use, "l/eq.txt", peak, "l/f.wav", one, "r/a R.txt", use, "r/eq.txt", "Preamp: 1 dB", "r/f.wav", one), []string{"l/a L.txt", "r/a R.txt"}, "line 1 of a R.txt: both folders have a file eq.txt, and they differ. Rename one of them"},
		"another WAV file":              {files("l/a L.txt", use, "l/eq.txt", peak, "l/f.wav", one, "r/a R.txt", use, "r/eq.txt", peak, "r/f.wav", other), []string{"l/a L.txt", "r/a R.txt"}, "line 2 of a R.txt: both folders have a file f.wav"},
		"a file named as the other one": {files("l/a L.txt", "Include: a R.txt", "l/a R.txt", "Preamp: 1 dB", "r/a R.txt", peak), []string{"l/a L.txt", "r/a R.txt"}, "a R.txt"},
	} {
		dir := folder(t, c.files)
		for _, paths := range [][]string{in(dir, c.paths...), in(dir, c.paths[1], c.paths[0])} {
			b, err := Open(Source{Paths: paths})
			if c.want == "" && (err != nil || !slices.Equal(names(b), []string{"a L.txt", "eq.txt", "f.wav", "a R.txt"})) || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%s: %v, want %q", name, err, c.want)
			}
		}
	}
}

// Two exports of one room, made by Room EQ Wizard.
func TestRealPair(t *testing.T) {
	l, r := realFiles(t, "rew/issue1003-left.txt"), realFiles(t, "rew/issue1003-right.txt")
	b, err := Open(Source{Paths: []string{r, l}, Rate: 48000})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := Open(Source{Paths: []string{realFiles(t, "rew/issue1003-both-combined-by-us.txt")}, Rate: 48000})
	if err != nil {
		t.Fatal(err)
	}
	for ch := range 2 {
		if !slices.Equal(b.Channels[ch][0].Taps, joined.Channels[ch][0].Taps) {
			t.Errorf("channel %d differs from the joined file", ch)
		}
	}
	t.Logf("%q, %q, %d lines ignored", b.Sides, b.Facts, len(b.Ignored))
}
