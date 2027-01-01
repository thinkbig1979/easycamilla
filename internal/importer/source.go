package importer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// Kind is the sort of correction. Cavern is empty, so that libraries of
// earlier versions keep their meaning.
type Kind string

const (
	Cavern Kind = ""
	WAV    Kind = "wav"
	Text   Kind = "text"
)

// Source is what the user gives: one file or folder, or several dropped files.
type Source struct {
	Paths []string
	// Left is the answer to the question which of Bundle.Sides is for the left
	// speaker. Empty: not answered.
	Left string
	// Both is the answer yes to the question of Bundle.AskBoth.
	Both bool
	// Rate is the sample rate of the audio system, for a text file that works
	// at every rate. Zero: 48 kHz.
	Rate int
}

// Original is an untouched copy of a file of the user.
type Original struct {
	Name string // relative, with slashes
	Data []byte
}

// Bundle is a correction that was read and checked, but not stored yet.
type Bundle struct {
	*Profile
	Kind      Kind
	Originals []Original // of a Cavern export, the .yml goes first
	// Sides are the two filters of a WAV import, or the names of two text files,
	// the left one first. Ask is set if that order is not certain, and nobody was
	// asked yet.
	Sides []string
	Ask   bool
	// AskBoth is set if there is one filter, and nobody said yet that it is for
	// both sides. Sides has one name then.
	AskBoth bool
	// Of a text file: Ignored are the lines that do nothing. AnyRate is set if
	// the filters can be made for other sample rates too.
	Ignored []string
	Facts   []string // what each side gets
	// Unused are files that the user gave, or that lie in the folder, and that
	// could have been a correction or a part of it. With the reason.
	Unused  []string
	AnyRate bool
	// Converted is the sample rate of the WAV files, if that is another one.
	Converted int
}

// ErrSides is returned if the user must say which filter is for the left speaker.
var ErrSides = errors.New("the names do not say which filter is for the left speaker")

// ErrBoth is returned if the user must say that one filter is for both sides.
var ErrBoth = errors.New("this is one filter, and the file does not say that it is for both sides")

// Limit for files that can come from anywhere, and for all of an import
// together. See maxSeconds for their length.
const maxWavBytes = 64 << 20

var (
	errTogether = fmt.Errorf("together, the files are larger than %d MB", maxWavBytes>>20)
	errNothing  = errors.New("there is nothing to answer with -left or -both: -left chooses between two filters, and -both is for one WAV filter")
)

// Open reads and checks a correction. It changes nothing.
func Open(src Source) (*Bundle, error) {
	b, files, err := open(src)
	if err != nil {
		return nil, showable(err, append(files, src.Paths...))
	}
	if b.Name = clean(b.Name); b.Name == "" {
		b.Name = "Correction"
	}
	return b, nil
}

// showable cleans the names of these files in an error. They can hold anything,
// also commands for a terminal.
func showable(err error, files []string) error {
	s := err.Error()
	for _, p := range files {
		if name := filepath.Base(p); name != clean(name) {
			s = strings.ReplaceAll(s, name, clean(name))
		}
	}
	if s = Printable(s); s == err.Error() {
		return err
	}
	return errors.New(s)
}

func open(src Source) (b *Bundle, files []string, err error) {
	kind, files, name, err := choose(src.Paths, src.Rate)
	if err != nil {
		return nil, files, err
	}
	if kind == Cavern {
		if src.Left != "" || src.Both {
			return nil, files, errNothing
		}
		p, read, err := load(files[0])
		if err == nil {
			err = checkExport(p)
		}
		if err != nil {
			return nil, files, err
		}
		b = &Bundle{Profile: p, Originals: read}
		b.Unused = unused(src.Paths, b)
		return b, files, nil
	}
	if kind == Text {
		b, err = openTexts(only(files, isText), only(files, isWav), src)
	} else {
		b, err = openWavs(files, src)
	}
	if err != nil {
		return nil, files, err
	}
	b.Kind, b.Name, b.File = kind, name, files[0]
	b.Unused = unused(src.Paths, b)
	return b, files, nil
}

func isType(path string, types ...string) bool {
	return slices.Contains(types, strings.ToLower(filepath.Ext(path)))
}

func isYml(path string) bool { return isType(path, ".yml", ".yaml") }

// An .irs file, for convolvers on Android, is a WAV file with another name.
func isWav(path string) bool  { return isType(path, ".wav", ".irs") }
func isText(path string) bool { return isType(path, ".txt") }

func stem(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

// choose finds out what to import, and a name for the profile. For a Cavern
// export, the only file can be its folder. rate is for the message if there are
// several corrections.
func choose(paths []string, rate int) (kind Kind, files []string, name string, err error) {
	if len(paths) == 0 {
		return "", nil, "", errors.New("no file was given")
	}
	for _, p := range paths {
		if p, err = filepath.Abs(p); err != nil {
			return "", nil, "", err
		}
		files = append(files, p)
	}
	folder, whole := filepath.Base(filepath.Dir(files[0])), ""
	if len(files) == 1 {
		info, err := os.Stat(files[0])
		if err != nil {
			return "", nil, "", err
		}
		if info.IsDir() {
			folder, whole = filepath.Base(files[0]), files[0]
			if files, err = inFolder(whole); err != nil {
				return "", nil, "", err
			}
		}
	}
	// The .yml of an export says how the WAV files next to it are used.
	ymls := only(files, isYml)
	if len(ymls) > 0 && whole != "" {
		return Cavern, []string{whole}, folder, nil // Load checks that it is the only one
	} else if len(ymls) > 1 {
		return "", nil, "", errors.New("import one export at a time")
	} else if len(ymls) == 1 {
		return Cavern, ymls, folder, nil
	}
	for _, p := range files {
		if isType(p, ".csv", ".tsv") {
			return "", nil, "", fmt.Errorf("%s is a table, which can be a measurement as well as a correction. Used as a correction, a measurement can be loud. Export a text file with EQ filters or WAV files instead", filepath.Base(p))
		}
		if !isWav(p) && !isText(p) {
			return "", nil, "", fmt.Errorf("cannot import %s. Choose the .yml file of a Cavern export, a text file with EQ filters, or WAV files with filters", filepath.Base(p))
		}
	}
	// So does a text file with filters. Another text file can be a readme.
	wavs, texts := only(files, isWav), only(files, isText)
	if given := texts; len(files) > 1 || whole != "" {
		if texts = withFilters(texts, len(wavs) > 0); len(texts) == 1 && leftAndRight(given) {
			texts = given // the error must be about the side without filters
		}
	}
	if len(texts) > 1 {
		if main := joins(texts); main != "" {
			texts = []string{main}
		} else if len(texts) > 2 || whole != "" && !leftAndRight(texts) {
			return "", nil, "", several(append(texts, wavs...), rate)
		}
	}
	if len(texts) > 0 {
		if name = folder; whole == "" && len(texts) == 2 {
			name = pairName(texts, folder)
		} else if whole == "" {
			name = stem(texts[0])
		}
		return Text, append(texts, wavs...), name, nil // openTexts wants to use them all
	}
	if len(wavs) == 0 {
		return "", nil, "", fmt.Errorf("there is no correction in %s: no .yml file from Cavern, no text file with EQ filters, and no WAV files", folder)
	}
	// Two files with one channel are one correction. Two stereo files are two.
	if len(wavs) > 2 || len(wavs) == 2 && header(wavs[0]).channels == 2 && header(wavs[1]).channels == 2 {
		return "", nil, "", several(wavs, rate)
	}
	if whole != "" {
		return WAV, wavs, folder, nil
	} else if len(wavs) == 1 {
		return WAV, wavs, stem(wavs[0]), nil
	}
	return WAV, wavs, pairName(wavs, folder), nil
}

// pairName is what the names of two files have in common, without the side.
func pairName(files []string, folder string) string {
	name, _ := cutSide(stem(files[0]))
	if other, _ := cutSide(stem(files[1])); name == "" || name != other {
		return folder
	}
	return name
}

// leftAndRight reports whether these are two files, clearly one for each side.
func leftAndRight(files []string) bool {
	if len(files) != 2 {
		return false
	}
	_, first := cutSide(stem(files[0]))
	_, second := cutSide(stem(files[1]))
	return first >= 0 && second >= 0 && first != second
}

// joins finds the text file that includes all others, directly or not.
func joins(texts []string) string {
	if len(texts) > maxIncludes+1 {
		return ""
	}
	known := map[string][]string{} // each file is read once
	includes := func(dir, name string) []string {
		path := filepath.Join(dir, name)
		if names, ok := known[path]; ok {
			return names
		}
		var names []string
		if o, err := beside(dir, name, true); err == nil {
			lines, _ := decode(o.Data)
			for _, l := range lines {
				if command, value, _ := command(strings.TrimSpace(l)); command == "Include" && len(names) < maxIncludes {
					names = append(names, filepath.Clean(strings.ReplaceAll(value, `\`, "/")))
				}
			}
		}
		known[path] = names
		return names
	}
	for i, main := range texts {
		dir, seen := filepath.Dir(main), map[string]bool{}
		for todo := []string{filepath.Base(main)}; len(todo) > 0; todo = todo[1:] {
			for _, name := range includes(dir, todo[0]) {
				if path := filepath.Join(dir, name); !seen[path] && len(seen) < maxIncludes {
					seen[path] = true
					todo = append(todo, name)
				}
			}
		}
		others := slices.Concat(texts[:i], texts[i+1:])
		if !slices.ContainsFunc(others, func(p string) bool { return !seen[p] }) {
			return main
		}
	}
	return ""
}

func only(files []string, is func(string) bool) (list []string) {
	for _, p := range files {
		if is(p) {
			list = append(list, p)
		}
	}
	return list
}

// inFolder lists what can be a correction.
func inFolder(dir string) (files []string, err error) {
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		if n := e.Name(); isYml(n) || (isWav(n) || isText(n)) && !strings.HasPrefix(n, ".") {
			files = append(files, filepath.Join(dir, n))
		}
	}
	return files, err
}

// unused names the files that could have been a correction, and are not in it.
// A single file is a choice: nothing is missing.
func unused(paths []string, b *Bundle) (list []string) {
	folder := filepath.Dir(b.File)
	if len(paths) == 1 {
		if info, err := os.Stat(paths[0]); err != nil || !info.IsDir() {
			return nil
		}
		paths, _ = inFolder(paths[0])
	}
	for _, p := range paths {
		if p, _ = filepath.Abs(p); isYml(p) || slices.ContainsFunc(b.Originals, func(o Original) bool {
			return o.Name == filepath.Base(p) || filepath.Join(folder, filepath.FromSlash(o.Name)) == p
		}) {
			continue
		}
		name, main := clean(filepath.Base(p)), clean(filepath.Base(b.File))
		if isWav(p) {
			list = append(list, name+": "+main+" does not use it")
			continue
		}
		switch on, off, err := switchedOn(p); {
		case err != nil:
			list = append(list, Printable(err.Error()))
		case on:
			list = append(list, name+": "+main+" goes first")
		case off:
			list = append(list, name+": all its filters are switched off")
		}
	}
	if more := len(list) - maxListed; more > 0 {
		list = append(list[:maxListed], fmt.Sprintf("And %d more files", more))
	}
	return list
}

// switchedOn tells if a text file has filters: on, or only ones that are off.
func switchedOn(path string) (on, off bool, err error) {
	raw, err := readFile(path, maxTextBytes)
	if err != nil {
		return false, false, err
	}
	lines, err := decode(raw)
	if err != nil {
		return false, false, fmt.Errorf("%s: %w", clean(filepath.Base(path)), err)
	}
	return slices.ContainsFunc(lines, isCommand), slices.ContainsFunc(lines, func(l string) bool { return isCommand(strings.TrimLeft(l, "# \t")) }), nil
}

// withFilters finds the text files with EQ filters. Files in which all of them
// are switched off count only if there is nothing else.
func withFilters(texts []string, wavs bool) []string {
	var on, off []string
	for _, p := range texts {
		// One with an error cannot be chosen, and the rest may be fine: see unused.
		if isOn, isOff, _ := switchedOn(p); isOn {
			on = append(on, p)
		} else if isOff {
			off = append(off, p)
		}
	}
	if len(on) == 0 && !wavs {
		return off
	}
	return on
}

// several is the error for more than one correction. It names them, with what
// helps to choose: the sample rates. rate is that of the system, zero: unknown.
func several(files []string, rate int) error {
	const show = 8
	var list strings.Builder
	mono := 0
	for i, p := range files {
		if i == show {
			fmt.Fprintf(&list, "\n- and %d more", len(files)-show)
			break
		}
		note := ""
		if isText(p) {
			if raw, err := readFile(p, maxTextBytes); err == nil && !bytes.Contains(raw, []byte("Convolution:")) && !bytes.Contains(raw, []byte("Include:")) {
				note = " (every rate)"
			}
		} else if h := header(p); h.rate > 0 {
			if h.channels == 1 {
				mono++
			}
			if note = fmt.Sprintf(" (%g kHz)", float64(h.rate)/1000); h.rate == rate {
				note = fmt.Sprintf(" (%g kHz, the rate of your system)", float64(h.rate)/1000)
			}
		}
		list.WriteString("\n- " + clean(filepath.Base(p)) + note)
	}
	pair, texts := "", only(files, isText)
	side := func(want int) bool {
		return slices.ContainsFunc(texts, func(p string) bool { _, s := cutSide(stem(p)); return s == want })
	}
	if mono > 1 || len(texts) == 2 && len(files) == 2 || side(0) && side(1) {
		pair = ", or the files for left and right together"
	}
	return fmt.Errorf("there are %d corrections here. Choose one file%s:%s", len(files), pair, &list)
}

type wavHeader struct{ rate, channels int }

// header reads the format of a WAV file, without its samples. Zero: not found.
func header(path string) (h wavHeader) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return h
	}
	defer f.Close()
	b := make([]byte, 4096) // the format comes before the samples
	n, _ := io.ReadFull(f, b)
	le := binary.LittleEndian
	for p := 12; p+24 <= n; {
		size := int(le.Uint32(b[p+4:]))
		if string(b[p:p+4]) == "fmt " {
			return wavHeader{int(le.Uint32(b[p+12:])), int(le.Uint16(b[p+10:]))}
		}
		p += 8 + size + size&1
	}
	return h
}

var sideNames = map[string]int{"l": 0, "fl": 0, "left": 0, "r": 1, "fr": 1, "right": 1}

// cutSide takes the side off the end of a name: 0 is left, 1 is right, and -1
// is not clear. Only a whole last word counts.
func cutSide(name string) (rest string, side int) {
	split := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	name = strings.TrimRightFunc(name, split)
	i := strings.LastIndexFunc(name, split) + 1
	if i > 0 { // the separator can be longer than one byte
		for i < len(name) && !utf8.RuneStart(name[i]) {
			i++
		}
	}
	side, ok := sideNames[strings.ToLower(name[i:])]
	if !ok {
		return name, -1
	}
	rest = strings.TrimRightFunc(name[:i], split)
	// "L+R" and "left and right" are both sides.
	before := strings.TrimSuffix(strings.ToLower(rest), " and")
	if _, other := cutSide(before); other >= 0 && other != side {
		return name, -1
	}
	return rest, side
}

// readFile reads a file of the user, but not one that never ends.
func readFile(path string, limit int64) ([]byte, error) {
	// Without O_NONBLOCK, opening a named pipe waits for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readAll(f, limit)
}

func readAll(f *os.File, limit int64) ([]byte, error) {
	name := filepath.Base(f.Name())
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is too large, the limit is %d MB", name, limit>>20)
	}
	return b, err
}

// readFir reads all channels of a WAV file with filters.
func readFir(name string, b []byte) (channels [][]float64, rate int, err error) {
	w, err := parseWav(b)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", name, err)
	}
	if w.rate < minRate || w.rate > maxRate {
		return nil, 0, fmt.Errorf("%s has a sample rate of %d Hz", name, w.rate)
	}
	if err := checkLength(name, w.frames(), w.rate); err != nil {
		return nil, 0, err
	}
	if w.channels > 8 {
		return nil, 0, fmt.Errorf("%s has %d channels", name, w.channels)
	}
	for ch := range w.channels {
		taps, err := w.channel(ch)
		if err != nil {
			return nil, 0, fmt.Errorf("%s, channel %d: %w", name, ch+1, err)
		}
		channels = append(channels, taps)
	}
	return channels, w.rate, nil
}

func checkLength(name string, samples, rate int) error {
	if seconds := float64(samples) / float64(rate); samples > maxSeconds*rate {
		return fmt.Errorf("%s lasts %.1f seconds, a filter lasts at most %d. This looks like a recording", name, seconds, maxSeconds)
	} else if samples > maxMade {
		return fmt.Errorf("%s has %d samples, and the limit is %d. That is %.1f seconds at %g kHz", name, samples, maxMade, seconds, float64(rate)/1000)
	}
	return nil
}

// checkLevel refuses what no correction does, before it reaches CamillaDSP or
// our own figures. The sum bounds the gain at every frequency.
func checkLevel(name string, taps []float64) error {
	sum := 0.0
	for _, v := range taps {
		sum += math.Abs(v)
	}
	if !(sum < 1e5) { // 100 dB
		return fmt.Errorf("%s is too loud to be a correction", name)
	} else if sum < 1e-5 {
		return fmt.Errorf("%s is almost silent", name)
	}
	return nil
}

// openTexts reads a text file, or two: one for each side. They must use all of
// these WAV files.
func openTexts(files, wavs []string, src Source) (*Bundle, error) {
	var names []string
	for _, path := range files {
		names = append(names, filepath.Base(path))
	}
	ask := false
	if len(files) == 2 {
		if names[0] == names[1] {
			return nil, sameName(names[0])
		} else if src.Both {
			return nil, errTwoFilters
		}
		swap, unclear, err := whichIsLeft(files, names, src.Left)
		if err != nil {
			return nil, err
		}
		if ask = unclear; swap {
			files = []string{files[1], files[0]}
			slices.Reverse(names)
		}
	}
	t, err := readTexts(files)
	if err != nil {
		return nil, err
	}
	if len(files) == 1 && !t.channel {
		if err := forOneSide(names[0]); err != nil {
			return nil, err
		}
	}
	if len(files) == 1 && (src.Left != "" || src.Both) {
		return nil, errNothing
	}
	b, err := t.bundle(src.Rate)
	if err != nil {
		return nil, err
	}
	for _, w := range wavs {
		if !slices.ContainsFunc(b.Originals, func(o Original) bool { return filepath.Base(o.Name) == filepath.Base(w) }) {
			return nil, several(append(files, wavs...), src.Rate)
		}
	}
	if len(files) == 2 {
		b.Sides, b.Ask = names, ask
	}
	return b, nil
}

// readTexts reads a text file, or the one for left and the one for right.
func readTexts(files []string) (*texts, error) {
	t := &texts{pair: len(files) == 2}
	for i, path := range files {
		raw, err := readFile(path, maxTextBytes)
		if err != nil {
			return nil, err
		}
		on := []int{0, 1}
		if t.pair {
			on = []int{i}
		}
		if err := t.main(filepath.Dir(path), filepath.Base(path), raw, on); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// Remake makes the filters of text files again, for another sample rate. These
// are the copies in the library: one file, or those for left and right, in that
// order. That was decided at the import, so the names mean nothing here.
func Remake(files []string, rate int) (*Bundle, error) {
	t, err := readTexts(files)
	if err != nil {
		return nil, showable(err, files)
	}
	b, err := t.bundle(rate)
	if err != nil {
		return nil, showable(err, files)
	}
	return b, nil
}

// forOneSide refuses a single file with a name that says it is for one speaker.
func forOneSide(name string) error {
	if _, side := cutSide(stem(name)); side >= 0 {
		return fmt.Errorf("%s is for the %s speaker only. Choose the files for both speakers together", name, []string{"left", "right"}[side])
	}
	return nil
}

func sameName(name string) error {
	return fmt.Errorf("both files have the same name, %s. Rename one of them", name)
}

var errTwoFilters = errors.New("there are two filters here, one for each side. Only a single filter can be used for both")

// whichIsLeft finds out if the second filter is the left one: from the answer
// of the user, otherwise from the names of two files. ask is set if neither
// says it. The answer is a real name, or else what the user saw. For the
// channels of one file it can also be 1 or 2.
func whichIsLeft(files, sides []string, left string) (swap, ask bool, err error) {
	if left != "" {
		labels := Labels(sides)
		for _, names := range [][]string{sides, labels, {"1", "2"}} {
			if i := slices.Index(names, left); i >= 0 && (names[0] != "1" || len(files) == 1) {
				return i == 1, false, nil
			}
		}
		return false, false, fmt.Errorf("%q is not one of the filters: %s", left, strings.Join(labels, ", "))
	}
	if len(files) != 2 {
		return false, false, nil
	}
	if !leftAndRight(files) {
		return false, true, nil
	}
	_, first := cutSide(stem(files[0]))
	return first == 1, false, nil
}

// openWavs makes a stereo correction of one stereo file, or two mono files.
func openWavs(files []string, src Source) (*Bundle, error) {
	b := &Bundle{}
	var taps [][]float64
	rate, size := 0, 0
	for _, path := range files {
		name := filepath.Base(path)
		for _, o := range b.Originals {
			if o.Name == name {
				return nil, sameName(name)
			}
		}
		data, err := readFile(path, maxWavBytes)
		if err != nil {
			return nil, err
		}
		if size += len(data); size > maxWavBytes {
			return nil, errTogether
		}
		channels, r, err := readFir(name, data)
		if err != nil {
			return nil, err
		}
		if rate != 0 && r != rate {
			return nil, fmt.Errorf("the files have different sample rates: %d and %d Hz", rate, r)
		}
		rate = r
		switch {
		case len(files) == 2 && len(channels) != 1:
			return nil, fmt.Errorf("%s has %d channels. Choose one stereo file, or two files with one channel each", name, len(channels))
		case len(channels) > 2:
			return nil, fmt.Errorf("%s has %d channels, only stereo can be used", name, len(channels))
		case len(files) == 1 && len(channels) == 1:
			if err := forOneSide(name); err != nil {
				return nil, err
			}
		}
		b.Originals = append(b.Originals, Original{name, data})
		for ch := range channels {
			side := name
			if len(channels) == 2 {
				side = fmt.Sprintf("%s, channel %d", name, ch+1)
			}
			if err := checkLevel(side, channels[ch]); err != nil {
				return nil, err
			}
			b.Sides, taps = append(b.Sides, side), append(taps, channels[ch])
		}
	}
	if len(taps) == 1 {
		if src.Left != "" {
			return nil, errNothing
		}
		b.AskBoth = !src.Both
		taps = append(taps, taps[0])
	} else if src.Both {
		return nil, errTwoFilters
	}
	swap, ask, err := whichIsLeft(files, b.Sides, src.Left)
	if err != nil {
		return nil, err
	}
	b.Ask = ask
	if swap {
		slices.Reverse(b.Sides)
		slices.Reverse(taps)
	}
	b.Profile = made(rate, [2]side{{taps: taps[0]}, {taps: taps[1]}})
	return b, nil
}

// MadeFile is the main file of Made. It is a .yml as Cavern writes it, so the
// rest of the program needs to know only one kind of profile.
const MadeFile = "filters.yml"

// side is what one speaker gets: an FIR, and a delay in samples.
type side struct {
	taps  []float64
	delay int
	room  int // added for the conversion of the other side
}

var sideLabels = [2]string{"FL", "FR"}

func made(rate int, sides [2]side) *Profile {
	p := &Profile{Rate: rate}
	for i, s := range sides {
		name := "channel_" + sideLabels[i]
		chain := []Filter{{Name: name, Path: "filter " + sideLabels[i] + ".wav", Taps: s.taps}}
		if d := s.delay + s.room; d > 0 {
			chain = append(chain, Filter{Name: name + "_delay", Delay: float64(d)})
		}
		p.Channels = append(p.Channels, chain)
	}
	return p
}

// Made are the files that CamillaDSP needs for filters we made ourselves. The
// samples are 64-bit, so nothing is rounded.
func (b *Bundle) Made() map[string][]byte {
	files := map[string][]byte{}
	filters, pipeline := "filters:\n", "pipeline:\n"
	for ch, chain := range b.Channels {
		pipeline += fmt.Sprintf("  - type: Filter\n    channels: [%d]\n    names:\n", ch)
		for _, f := range chain {
			if f.Taps != nil {
				files[f.Path] = wav64(b.Rate, f.Taps)
				filters += fmt.Sprintf("  %s:\n    type: Conv\n    parameters:\n      type: Wav\n      filename: %s\n", f.Name, f.Path)
			} else {
				filters += fmt.Sprintf("  %s:\n    type: Delay\n    parameters:\n      delay: %.0f\n      unit: samples\n", f.Name, f.Delay)
			}
			pipeline += "      - " + f.Name + "\n"
		}
	}
	files[MadeFile] = []byte(filters + pipeline)
	return files
}
