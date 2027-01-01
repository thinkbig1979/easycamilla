package importer

import (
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
)

// Source is what the user gives: one file or folder, or several dropped files.
type Source struct {
	Paths []string
	// Left is the answer to the question which of Bundle.Sides is for the left
	// speaker. Empty: not answered.
	Left string
	// Both is the answer yes to the question of Bundle.AskBoth.
	Both bool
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
	Originals []Original // not for a Cavern export: its files are in the Profile
	// Sides are the two filters of a WAV import, the left one first. Ask is set
	// if that order is not certain, and nobody was asked yet.
	Sides []string
	Ask   bool
	// AskBoth is set if there is one filter, and nobody said yet that it is for
	// both sides. Sides has one name then.
	AskBoth bool
}

// ErrSides is returned if the user must say which filter is for the left speaker.
var ErrSides = errors.New("the names do not say which filter is for the left speaker")

// ErrBoth is returned if the user must say that one filter is for both sides.
var ErrBoth = errors.New("this is one filter, and the file does not say that it is for both sides")

// Limits for files that can come from anywhere. The longest filter is 5.5 s at 48 kHz.
const (
	maxWavBytes = 64 << 20
	maxTaps     = 1 << 18
)

// Open reads and checks a correction. It changes nothing.
func Open(src Source) (*Bundle, error) {
	kind, files, name, err := choose(src.Paths)
	if err != nil {
		return nil, err
	}
	if kind == Cavern {
		p, err := Load(files[0])
		if err != nil {
			return nil, err
		}
		return &Bundle{Profile: p}, nil
	}
	b, err := openWavs(files, src)
	if err != nil {
		return nil, err
	}
	b.Kind, b.Name, b.File = kind, name, files[0]
	return b, nil
}

func isType(path string, types ...string) bool {
	return slices.Contains(types, strings.ToLower(filepath.Ext(path)))
}

func isYml(path string) bool { return isType(path, ".yml", ".yaml") }
func isWav(path string) bool { return isType(path, ".wav") }

func stem(path string) string {
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

// choose finds out what to import, and a name for the profile. For a Cavern
// export, the only file can be its folder.
func choose(paths []string) (kind Kind, files []string, name string, err error) {
	if len(paths) == 0 {
		return "", nil, "", errors.New("no file was given")
	}
	for _, p := range paths {
		if p, err = filepath.Abs(p); err != nil {
			return "", nil, "", err
		}
		files = append(files, p)
	}
	folder := filepath.Base(filepath.Dir(files[0]))
	if len(files) == 1 {
		info, err := os.Stat(files[0])
		if err != nil {
			return "", nil, "", err
		}
		if info.IsDir() {
			folder = filepath.Base(files[0])
			entries, err := os.ReadDir(files[0])
			if err != nil {
				return "", nil, "", err
			}
			var wavs []string
			for _, e := range entries {
				if isYml(e.Name()) {
					return Cavern, files, folder, nil // Load checks that it is the only one
				}
				if isWav(e.Name()) && !strings.HasPrefix(e.Name(), ".") {
					wavs = append(wavs, filepath.Join(files[0], e.Name()))
				}
			}
			if len(wavs) == 0 {
				return "", nil, "", fmt.Errorf("there is no correction in the folder %s: no .yml file from Cavern, and no WAV files", folder)
			}
			return WAV, wavs, folder, tooMany(wavs)
		}
	}
	// The .yml of an export says how the WAV files next to it are used.
	var ymls []string
	for _, p := range files {
		if isYml(p) {
			ymls = append(ymls, p)
		}
	}
	if len(ymls) > 1 {
		return "", nil, "", errors.New("import one export at a time")
	} else if len(ymls) == 1 {
		return Cavern, ymls, folder, nil
	}
	for _, p := range files {
		if isType(p, ".csv", ".tsv") {
			return "", nil, "", fmt.Errorf("%s is a table, which can be a measurement as well as a correction. Used as a correction, a measurement can be loud. Export WAV files with filters instead", filepath.Base(p))
		}
		if !isWav(p) {
			return "", nil, "", fmt.Errorf("cannot import %s. Choose the .yml file of a Cavern export, or WAV files with filters", filepath.Base(p))
		}
	}
	if len(files) == 1 {
		return WAV, files, stem(files[0]), nil
	}
	name, _ = cutSide(stem(files[0]))
	if other, _ := cutSide(stem(files[1])); name == "" || name != other {
		name = folder
	}
	return WAV, files, name, tooMany(files)
}

func tooMany(wavs []string) error {
	if len(wavs) > 2 {
		return fmt.Errorf("found %d WAV files. Choose one stereo file, or one file for the left and one for the right speaker", len(wavs))
	}
	return nil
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
	if side, ok := sideNames[strings.ToLower(name[i:])]; ok {
		return strings.TrimRightFunc(name[:i], split), side
	}
	return name, -1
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
	if w.rate < 8000 || w.rate > 768000 {
		return nil, 0, fmt.Errorf("%s has a sample rate of %d Hz", name, w.rate)
	}
	if w.frames() > maxTaps {
		return nil, 0, fmt.Errorf("%s has %d samples per channel, a filter has at most %d. This looks like a recording", name, w.frames(), maxTaps)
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

// openWavs makes a stereo correction of one stereo file, or two mono files.
func openWavs(files []string, src Source) (*Bundle, error) {
	b := &Bundle{}
	var taps [][]float64
	var answers [][]string // what the user can call each filter
	rate := 0
	for _, path := range files {
		name := filepath.Base(path)
		for _, o := range b.Originals {
			if o.Name == name {
				return nil, fmt.Errorf("both files have the same name, %s. Rename one of them", name)
			}
		}
		data, err := readFile(path, maxWavBytes)
		if err != nil {
			return nil, err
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
			if _, side := cutSide(stem(name)); side >= 0 {
				return nil, fmt.Errorf("%s is for the %s speaker only. Choose the files for both speakers together", name, []string{"left", "right"}[side])
			}
		}
		b.Originals = append(b.Originals, Original{name, data})
		for ch := range channels {
			side, answer := name, []string{name}
			if len(channels) == 2 {
				side = fmt.Sprintf("%s, channel %d", name, ch+1)
				answer = []string{side, fmt.Sprint(ch + 1)}
			}
			if err := checkLevel(side, channels[ch]); err != nil {
				return nil, err
			}
			b.Sides, answers, taps = append(b.Sides, side), append(answers, answer), append(taps, channels[ch])
		}
	}
	if len(taps) == 1 {
		b.AskBoth = !src.Both
		taps = append(taps, taps[0])
	} else if src.Both {
		return nil, errors.New("there are two filters here, one for each side. Only a single filter can be used for both")
	}
	swap, left := false, src.Left
	if left != "" {
		i := slices.IndexFunc(answers, func(a []string) bool { return slices.Contains(a, left) })
		if i < 0 {
			return nil, fmt.Errorf("%q is not one of the filters: %s", left, strings.Join(b.Sides, ", "))
		}
		swap = i == 1
	} else if len(files) == 2 {
		_, first := cutSide(stem(files[0]))
		_, second := cutSide(stem(files[1]))
		b.Ask = first < 0 || second < 0 || first == second
		swap = !b.Ask && first == 1
	}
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
}

var sideLabels = [2]string{"FL", "FR"}

func made(rate int, sides [2]side) *Profile {
	p := &Profile{Rate: rate}
	for i, s := range sides {
		name := "channel_" + sideLabels[i]
		chain := []Filter{{Name: name, Path: "filter " + sideLabels[i] + ".wav", Taps: s.taps}}
		if s.delay > 0 {
			chain = append(chain, Filter{Name: name + "_delay", Delay: float64(s.delay)})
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
