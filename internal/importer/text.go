package importer

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Text files with EQ filters, in the notation of Equalizer APO, which other
// programs write too. That program skips a line that it cannot read. Here such
// a line is an error, so that nobody hears half a correction.

// Limits for files that can come from anywhere.
const (
	maxTextBytes = 4 << 20 // of all text files together
	maxLines     = 20000   // the same
	maxFilters   = 100     // per side
	maxFiles     = 8       // Convolution lines
	maxDB        = 100     // of one value
	maxPoints    = 20000   // of all curves
	maxCurves    = 16
	maxDelay     = 5   // seconds
	maxListed    = 200 // ignored lines
	maxIncludes  = 32  // Include lines that are followed
	maxDepth     = 8   // files that include each other
)

// refused are the commands that we cannot do exactly.
var refused = map[string]string{
	"Copy":               "mixes or copies channels, which is not supported",
	"Device":             "limits the filters to some devices. Keep only the filters for this output, without the Device line",
	"Stage":              "chooses another place for the filters, which is not supported",
	"If":                 "is a condition, which is not supported. Keep only the lines that you need",
	"ElseIf":             "is a condition, which is not supported. Keep only the lines that you need",
	"Else":               "is a condition, which is not supported. Keep only the lines that you need",
	"EndIf":              "is a condition, which is not supported. Keep only the lines that you need",
	"Eval":               "is a formula, which is not supported. Write the value itself",
	"VSTPlugin":          "needs a plugin, which is not supported",
	"LoudnessCorrection": "changes with the volume, which is not supported",
}

var allowed = []string{"Preamp", "Delay", "Channel", "Filter", "Convolution", "GraphicEQ", "Include"}

// command finds the command of a line. wrong is the right spelling, if only
// the capitals differ.
func command(line string) (name, value, wrong string) {
	key, value, found := strings.Cut(line, ":")
	if !found {
		return "", "", ""
	}
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	if numbered.MatchString(key) {
		key = strings.TrimRightFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsDigit(r) })
	} else if strings.HasPrefix(key, "Filter") && switched.MatchString(value) {
		key = "Filter" // "Filter A: ON ..." counts too
	}
	if refused[key] != "" || slices.Contains(allowed, key) {
		return key, value, ""
	}
	for name := range refused {
		if strings.EqualFold(name, key) {
			return "", "", name
		}
	}
	for _, name := range allowed {
		if strings.EqualFold(name, key) {
			return "", "", name
		}
	}
	return "", "", ""
}

var (
	numbered = regexp.MustCompile(`(?i)^filter\s*\d*$`)
	switched = regexp.MustCompile(`^(ON|OFF)\b`)
	off      = regexp.MustCompile(`^OFF\s+(?:[^N]|N[^o])`) // OFF with a filter, not OFF None
)

// place is a line of a text file. The file has no name if it is the only one.
type place struct {
	file string
	line int
}

func (p place) String() string {
	if p.file == "" {
		return fmt.Sprintf("line %d", p.line)
	}
	return fmt.Sprintf("line %d of %s", p.line, clean(p.file))
}

// title is the place at the start of a line on screen.
func (p place) title() string { return "L" + p.String()[1:] }

func lineError(at place, format string, a ...any) error {
	return fmt.Errorf("%v: %w", at, fmt.Errorf(format, a...))
}

type convolution struct {
	place
	name    string // of the original
	channel int    // of the file, counted around
}

// chain is what the file does with one side. The order does not matter,
// because every part is linear and nothing mixes the sides.
type chain struct {
	preamp  float64 // dB
	filters []eqFilter
	files   []convolution
	curves  []curve
	delays  []delay
	from    []string // the included files that do something here
}

type delay struct {
	value float64
	ms    bool // otherwise samples
}

// texts is what a text file does, with the files that it includes, for any
// sample rate. Or what two text files do, each for its own side.
type texts struct {
	sides     [2]chain
	ignored   []string
	originals []Original
	mains     []string // the names of the one or two files
	channel   bool     // a line chooses channels
	active    int      // lines that do something
	off       int      // filters that are switched off

	wavs map[string][][]float64 // by the name of the original
	own  int                    // the sample rate of the WAV files

	pair  bool
	named bool     // there is more than one file, so a place has its name
	dir   string   // where the names of files count from
	stack []string // the files that are being read, the main one first

	dots    int    // frequencies with a dot for the thousands
	dot     string // the first one, for the user
	samples string // the first place with a delay in samples

	size, lines, includes, files, points, curves, bytes int // for the limits
}

// decode returns the lines of a text file from any system.
func decode(raw []byte) ([]string, error) {
	var s string
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	switch {
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}):
		var order binary.ByteOrder = binary.LittleEndian
		if raw[0] == 0xfe {
			order = binary.BigEndian
		}
		var u []uint16
		for raw = raw[2:]; len(raw) >= 2; raw = raw[2:] {
			u = append(u, order.Uint16(raw))
		}
		s = string(utf16.Decode(u))
	case wide(raw) != nil:
		order := wide(raw)
		var u []uint16
		for ; len(raw) >= 2; raw = raw[2:] {
			u = append(u, order.Uint16(raw))
		}
		s = string(utf16.Decode(u))
	case utf8.Valid(raw):
		s = string(raw)
	default: // a Windows code page. Only names and remarks can have such letters.
		r := make([]rune, len(raw))
		for i, b := range raw {
			r[i] = rune(b)
		}
		s = string(r)
	}
	if strings.ContainsRune(s, 0) {
		return nil, errors.New("this is not a text file")
	}
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		return nil, fmt.Errorf("the file has %d lines, the limit is %d", len(lines), maxLines)
	}
	return lines, nil
}

// wide recognises UTF-16 without a mark, if that is certain: in a file with
// filters, nearly every second byte is zero, and no other one. Otherwise nil.
func wide(raw []byte) binary.ByteOrder {
	var zeros [2]int
	for i, b := range raw {
		if b == 0 {
			zeros[i%2]++
		}
	}
	switch most := len(raw) / 2 * 9 / 10; {
	case len(raw) < 16 || len(raw)%2 != 0:
		return nil
	case zeros[0] == 0 && zeros[1] >= most:
		return binary.LittleEndian
	case zeros[1] == 0 && zeros[0] >= most:
		return binary.BigEndian
	}
	return nil
}

// Clean makes a name from a file fit to show in a window or a terminal.
func Clean(s string) string { return clean(s) }

// Labels are names to choose from, fit to show, and never the same.
func Labels(names []string) (list []string) {
	for _, n := range names {
		list = append(list, clean(n))
	}
	if len(list) == 2 && list[0] == list[1] {
		list[0] += " (1)"
		list[1] += " (2)"
	}
	return list
}

// Printable takes out what a terminal would obey, and keeps the lines.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// clean makes a line fit to show: no control characters, and not too long. It
// keeps both ends, because the side is at the end of a name.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		} else if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 120 {
		s = string(r[:60]) + "..." + string(r[len(r)-57:])
	}
	return strings.TrimSpace(s)
}

// main reads a file of the user, for these sides.
func (t *texts) main(dir, name string, raw []byte, on []int) error {
	t.dir, t.stack, t.mains = dir, []string{name}, append(t.mains, name)
	err := t.keep(Original{name, raw})
	var lines []string
	if err == nil {
		lines, err = t.load(raw)
	}
	if err != nil {
		if t.pair {
			err = fmt.Errorf("%s: %w", clean(name), err)
		}
		return err
	}
	t.named = t.pair || slices.ContainsFunc(lines, isInclude)
	active, off := t.active, t.off
	if _, _, err := t.read(lines, on); err != nil || t.active > active {
		return err
	}
	file, none := "this file", ""
	if t.pair {
		file, none = clean(name), ". If this speaker needs none, add the line: Preamp: 0 dB"
	}
	if t.off > off {
		return fmt.Errorf("no filter is switched on in %s. Open it in a text editor, and remove the # before the one you want, or change OFF to ON%s", file, none)
	}
	return fmt.Errorf("there is no filter in %s%s", file, none)
}

// keep adds an original. Those of a pair can come from two folders, and go to
// one place in the library.
func (t *texts) keep(o Original) error {
	for _, x := range t.originals {
		if x.Name == o.Name {
			if !bytes.Equal(x.Data, o.Data) {
				return fmt.Errorf("both folders have a file %s, and they differ. Rename one of them", clean(o.Name))
			}
			return nil
		}
	}
	if t.bytes += len(o.Data); t.bytes > maxWavBytes {
		return errTogether
	}
	t.originals = append(t.originals, o)
	return nil
}

// load returns the lines of a text file, within the limits for all files.
func (t *texts) load(raw []byte) ([]string, error) {
	if t.size += len(raw); t.size > maxTextBytes {
		return nil, fmt.Errorf("together, the text files are larger than %d MB", maxTextBytes>>20)
	}
	lines, err := decode(raw)
	if t.lines += len(lines); err == nil && t.lines > maxLines {
		err = fmt.Errorf("together, the text files have more than %d lines", maxLines)
	}
	return lines, err
}

// include reads the file of an Include line, for these sides. The result tells
// if its last Channel line leaves other sides selected.
func (t *texts) include(at place, value string, on []int) (name string, moved bool, err error) {
	if t.includes++; t.includes > maxIncludes {
		return "", false, lineError(at, "there are more than %d Include lines", maxIncludes)
	}
	if len(t.stack) > maxDepth {
		return "", false, lineError(at, "the files include each other more than %d files deep", maxDepth)
	}
	o, err := t.beside(value, true)
	if err != nil {
		return "", false, lineError(at, "%w", err)
	}
	if i := slices.Index(t.stack, o.Name); i >= 0 {
		through := ""
		if rest := t.stack[i+1:]; len(rest) > 0 {
			through = ", through " + list(rest)
		}
		return "", false, lineError(at, "%s includes itself%s", clean(o.Name), through)
	}
	lines, err := t.load(o.Data)
	if err != nil {
		if t.size <= maxTextBytes && t.lines <= maxLines { // it is about this file
			err = fmt.Errorf("%s: %w", clean(o.Name), err)
		}
		return "", false, lineError(at, "%w", err)
	}
	t.stack = append(t.stack, o.Name)
	after, loose, err := t.read(lines, on)
	t.stack = t.stack[:len(t.stack)-1]
	return o.Name, loose != "" || !slices.Equal(after, on), err
}

// read reads the lines of the last file of the stack. It starts with these
// sides selected, and returns those at the end. The reference of this notation
// does not say if a choice of channels in an included file holds after it.
// loose is such a file, if no Channel line came after it.
func (t *texts) read(lines []string, start []int) (on []int, loose string, err error) {
	file, included := t.stack[len(t.stack)-1], len(t.stack) > 1
	on = start
	for i, line := range lines {
		at := place{line: i + 1}
		if t.named {
			at.file = file
		}
		ignore := func(format string, a ...any) {
			t.ignored = append(t.ignored, at.title()+fmt.Sprintf(format, a...))
		}
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if line[0] == '#' {
			if line = strings.TrimSpace(strings.TrimLeft(line, "#")); isCommand(line) {
				t.off++
				ignore(", switched off by #: %s", clean(line))
			}
			continue
		}
		name, value, wrong := command(line)
		if wrong != "" {
			return nil, "", lineError(at, "write %q with these capitals, otherwise other programs skip the line", wrong)
		}
		if name == "" {
			ignore(": %s", clean(line))
			continue
		}
		if name != "Convolution" && name != "Include" { // a file name can have a #
			value, _, _ = strings.Cut(value, "#")
			value = strings.TrimSpace(value)
		}
		if name == "Device" && strings.EqualFold(value, "all") || name == "Stage" && value == "post-mix" {
			continue
		}
		if why := refused[name]; why != "" {
			return nil, "", lineError(at, "%s %s", name, why)
		}
		if strings.Contains(value, "`") {
			return nil, "", lineError(at, "formulas are not supported. Write the value itself")
		}
		if name == "Convolution" || name == "Include" {
			if value == "" {
				return nil, "", lineError(at, "the name of the %s file is missing", map[string]string{"Convolution": "WAV", "Include": "text"}[name])
			} else if strings.Contains(file, "/") {
				return nil, "", lineError(at, "it is not clear from which folder this name counts. Put %s and the file it names in the folder of the main file", clean(file))
			}
		}
		if loose != "" && name != "Channel" {
			return nil, "", lineError(at, "%s chooses a channel, and programs can differ in what that does to the lines after it. Put a Channel line before this one", clean(loose))
		}
		// each changes the selected sides.
		each := func(f func(i int, c *chain)) {
			t.active++
			for i, side := range on {
				c := &t.sides[side]
				f(i, c)
				for _, name := range t.stack[1:] {
					if !slices.Contains(c.from, name) {
						c.from = append(c.from, name)
					}
				}
			}
		}
		switch name {
		case "Channel":
			next, err := channels(value)
			if err != nil {
				return nil, "", lineError(at, "%w", err)
			}
			t.channel = true
			if t.pair {
				if len(next) == 1 {
					return nil, "", lineError(at, "Channel chooses a speaker, but two files were given, one for each speaker. Remove this line, or import the file alone")
				}
				continue // all of its own side
			}
			if included && len(start) == 1 && !slices.Equal(next, start) {
				return nil, "", lineError(at, "this file is included for one side, and chooses another channel. Programs can differ in what that does. Remove this line")
			}
			on, loose = next, ""
		case "Include":
			before := t.active
			name, moved, err := t.include(at, value, on)
			if err != nil {
				return nil, "", err
			}
			if t.active == before {
				ignore(": Include: %s, which has no filter", clean(name))
			}
			if moved {
				loose = name
			}
		case "Preamp":
			v, err := amount(value, "dB")
			if err != nil {
				return nil, "", lineError(at, "%w. Expected, for example: Preamp: -6 dB", err)
			}
			each(func(_ int, c *chain) { c.preamp += v })
		case "Delay":
			d := delay{ms: true}
			if d.value, err = amount(value, "ms"); err != nil {
				d.ms = false
				d.value, err = amount(value, "samples")
			}
			if err != nil || d.value < 0 {
				return nil, "", lineError(at, "%q is not a delay. Expected, for example: Delay: 2.5 ms", clean(value))
			}
			if !d.ms && t.samples == "" {
				t.samples = at.title()
			}
			each(func(_ int, c *chain) { c.delays = append(c.delays, d) })
		case "Filter":
			f, err := filter(value)
			if err != nil {
				return nil, "", lineError(at, "%w", err)
			} else if f == nil {
				if t.off++; off.MatchString(value) { // not the empty ones of Room EQ Wizard
					ignore(", switched off: %s", clean(line))
				}
				continue
			}
			if f.dot != "" {
				if t.dots++; t.dots == 1 {
					t.dot = fmt.Sprintf("%s: %s Hz is read as %g Hz", at.title(), f.dot, f.fc)
				}
			}
			f.place = at
			each(func(_ int, c *chain) { c.filters = append(c.filters, *f) })
		case "GraphicEQ":
			g, err := parseCurve(value)
			if err != nil {
				return nil, "", lineError(at, "%w", err)
			}
			g.place = at
			if t.curves++; t.curves > maxCurves {
				return nil, "", lineError(at, "there are more than %d GraphicEQ lines", maxCurves)
			}
			if t.points += len(g.points); t.points > maxPoints {
				return nil, "", lineError(at, "there are more than %d points", maxPoints)
			}
			each(func(_ int, c *chain) { c.curves = append(c.curves, g) })
		case "Convolution":
			if t.files++; t.files > maxFiles {
				return nil, "", lineError(at, "there are more than %d Convolution lines", maxFiles)
			}
			name, err := t.wav(value)
			if err != nil {
				return nil, "", lineError(at, "%w", err)
			}
			each(func(i int, c *chain) { c.files = append(c.files, convolution{at, name, i}) })
		}
		for _, c := range t.sides {
			if len(c.filters) > maxFilters {
				return nil, "", lineError(at, "there are more than %d filters for one side", maxFilters)
			}
		}
	}
	return on, loose, nil
}

// wav reads the file of a Convolution line.
func (t *texts) wav(value string) (name string, err error) {
	o, err := t.beside(value, false)
	if err != nil || t.wavs[o.Name] != nil {
		return o.Name, err
	}
	taps, rate, err := readFir(o.Name, o.Data)
	if err != nil {
		return "", err
	}
	if t.own != 0 && rate != t.own {
		return "", fmt.Errorf("%s is for %g kHz, another file for %g kHz", o.Name, float64(rate)/1000, float64(t.own)/1000)
	}
	if t.wavs == nil {
		t.wavs = map[string][][]float64{}
	}
	t.wavs[o.Name], t.own = taps, rate
	return o.Name, nil
}

// beside reads a file next to the main file, and keeps it.
func (t *texts) beside(name string, text bool) (Original, error) {
	o, err := beside(t.dir, name, text)
	if err == nil {
		err = t.keep(o)
	}
	return o, err
}

// list names some files.
func list(names []string) string {
	const show = 4
	var s []string
	for _, n := range names[:min(len(names), show)] {
		s = append(s, clean(n))
	}
	if more := len(names) - show; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(s, ", "), more)
	}
	return strings.Join(s, ", ")
}

func isInclude(line string) bool {
	name, _, _ := command(line)
	return name == "Include"
}

func isCommand(line string) bool {
	name, _, _ := command(line)
	return name != ""
}

// channels reads a selection. The result has each side once, in the order of
// the device, as the channels of a Convolution file are dealt out.
func channels(value string) ([]int, error) {
	var on [2]bool
	words := strings.Fields(value)
	for _, w := range words {
		switch strings.ToUpper(w) {
		case "ALL":
			on = [2]bool{true, true}
		case "L", "1":
			on[0] = true
		case "R", "2":
			on[1] = true
		default:
			return nil, fmt.Errorf("channel %q is not left or right, and only stereo can be used", clean(w))
		}
	}
	if len(words) == 0 {
		return nil, errors.New("the channel is missing. Expected, for example: Channel: L")
	}
	var list []int
	for i, v := range on {
		if v {
			list = append(list, i)
		}
	}
	return list, nil
}

var (
	digits    = regexp.MustCompile(`^[+-]?\d+([.,]\d*)?([eE][+-]?\d+)?$|^[+-]?[.,]\d+$`)
	thousands = regexp.MustCompile(`^\d+\.\d{3}$`)
	unclear   = regexp.MustCompile(`^(\d{1,3}),(\d{3})$`)
	glued     = regexp.MustCompile(`^([+-]?[\d.,]+(?:[eE][+-]?\d+)?)((?i)dB|Hz|ms|samples)$`)
)

// number reads a number, with a dot or a comma.
func number(s string) (float64, error) {
	if !digits.MatchString(s) {
		return 0, fmt.Errorf("%q is not a number", clean(s))
	}
	v, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
	if err != nil || math.Abs(v) > 1e6 {
		return 0, fmt.Errorf("%s is out of range", clean(s))
	}
	return v, nil
}

// decibels reads a gain. No correction needs more.
func decibels(s string) (float64, error) {
	v, err := number(s)
	if err == nil && math.Abs(v) > maxDB {
		err = fmt.Errorf("%g dB is too much for a correction", v)
	}
	return v, err
}

// frequency reads Hz. Room EQ Wizard writes 1250 as 1.250 in some countries.
func frequency(s string) (float64, error) {
	if m := unclear.FindStringSubmatch(s); m != nil {
		return 0, fmt.Errorf("%s Hz can mean %s%s or %s.%s. Write it without the comma", s, m[1], m[2], m[1], strings.TrimRight(m[2], "0"))
	}
	if thousands.MatchString(s) {
		s = strings.Replace(s, ".", "", 1)
	}
	return number(s)
}

// words splits a value, also where a number and its unit stick together.
func words(value string) (list []string) {
	for _, w := range strings.Fields(value) {
		if m := glued.FindStringSubmatch(w); m != nil {
			list = append(list, m[1], m[2])
		} else {
			list = append(list, w)
		}
	}
	return list
}

// amount reads a number with its unit, and nothing else.
func amount(value, unit string) (float64, error) {
	w := words(value)
	if len(w) != 2 || !strings.EqualFold(w[1], unit) {
		return 0, fmt.Errorf("%q has no number in %s", clean(value), unit)
	}
	if unit == "dB" {
		return decibels(w[0])
	}
	return number(w[0])
}

type eqType struct {
	kind   eqKind
	needs  bool    // a Q or a bandwidth
	q      float64 // the default
	corner bool
}

var eqTypes = map[string]eqType{
	"PK": {kind: peaking, needs: true}, "PEQ": {kind: peaking, needs: true}, "Modal": {kind: peaking, needs: true},
	"LP": {kind: lowPass, q: math.Sqrt2 / 2}, "LPQ": {kind: lowPass, q: math.Sqrt2 / 2},
	"HP": {kind: highPass, q: math.Sqrt2 / 2}, "HPQ": {kind: highPass, q: math.Sqrt2 / 2},
	"BP": {kind: bandPass, q: math.Sqrt2 / 2}, "NO": {kind: notch, q: 30}, "AP": {kind: allPass, needs: true},
	"LS": {kind: lowShelf, corner: true}, "LSC": {kind: lowShelf}, "HS": {kind: highShelf, corner: true}, "HSC": {kind: highShelf},
}

// filter reads the value of a Filter line. It returns nil if that is off.
func filter(value string) (*eqFilter, error) {
	w := words(value)
	if len(w) == 0 || w[0] != "ON" && w[0] != "OFF" {
		return nil, errors.New("a filter starts with ON or OFF. Expected, for example: Filter: ON PK Fc 100 Hz Gain -3 dB Q 2")
	}
	if w[0] == "OFF" || len(w) == 2 && w[1] == "None" {
		return nil, nil
	}
	if len(w) == 1 {
		return nil, errors.New("the type of the filter is missing")
	}
	if w[1] == "IIR" {
		return nil, errors.New("IIR coefficients work at one sample rate only, and are not supported")
	}
	t, ok := eqTypes[w[1]]
	if !ok {
		return nil, fmt.Errorf("filter type %q is not known. The types are PK, PEQ, Modal, LP, LPQ, HP, HPQ, BP, NO, AP, LS, LSC, HS and HSC", clean(w[1]))
	}
	f := &eqFilter{kind: t.kind}
	kind := w[1]
	w = w[2:]
	if len(w) >= 2 && strings.EqualFold(w[1], "dB") { // LSC 6 dB Fc ...
		v, err := decibels(w[0])
		if err != nil {
			return nil, err
		} else if !f.shelf() {
			return nil, fmt.Errorf("a slope of %g dB does not belong to %s", v, kind)
		} else if v <= 0 {
			return nil, errors.New("the slope must be more than 0 dB")
		}
		f.slope = v / 12
		w = w[2:]
	}
	seen := map[string]bool{}
	for len(w) > 0 {
		key := w[0]
		if key == "T60" { // a remark of Room EQ Wizard: T60 target 100 ms
			if w = w[1:]; len(w) >= 3 && w[0] == "target" && strings.EqualFold(w[2], "ms") {
				w = w[3:]
			}
			continue
		}
		unit := map[string]string{"Fc": "Hz", "Gain": "dB", "Q": "", "BW": "Oct"}
		u, known := unit[key]
		if !known {
			return nil, fmt.Errorf("%q is not known in a filter", clean(key))
		}
		if seen[key] {
			return nil, fmt.Errorf("%s is given twice", key)
		}
		seen[key] = true
		w = w[1:]
		if key == "BW" { // the unit comes first
			if len(w) == 0 || !strings.EqualFold(w[0], u) {
				return nil, errors.New("only a bandwidth in octaves is supported: BW Oct 0.5")
			}
			w, u = w[1:], ""
		}
		if len(w) == 0 {
			return nil, fmt.Errorf("the value of %s is missing", key)
		}
		read := map[string]func(string) (float64, error){"Fc": frequency, "Gain": decibels}[key]
		if read == nil {
			read = number
		}
		if key == "Fc" && thousands.MatchString(w[0]) {
			f.dot = w[0]
		}
		v, err := read(w[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		if w = w[1:]; u != "" {
			if len(w) == 0 || !strings.EqualFold(w[0], u) {
				return nil, fmt.Errorf("%s must be in %s", key, u)
			}
			w = w[1:]
		}
		if key != "Gain" && v <= 0 {
			return nil, fmt.Errorf("%s must be more than 0", key)
		}
		switch key {
		case "Fc":
			f.fc = v
		case "Gain":
			f.gain = v
		case "Q":
			f.q = v
		case "BW":
			f.bw = v
		}
	}
	hasGain := f.shelf() || f.kind == peaking
	switch {
	case !seen["Fc"]:
		return nil, errors.New("Fc is missing, the frequency of the filter")
	case hasGain && !seen["Gain"]:
		return nil, fmt.Errorf("%s needs a Gain", kind)
	case !hasGain && f.gain != 0:
		return nil, fmt.Errorf("%s has no Gain", kind)
	case seen["Q"] && seen["BW"]:
		return nil, errors.New("give Q or BW, not both")
	case f.shelf() && seen["BW"]:
		return nil, errors.New("BW is not supported for a shelf. Use Q, or a slope in dB")
	case f.slope > 0 && seen["Q"]:
		return nil, errors.New("give Q or a slope in dB, not both")
	case t.needs && f.q == 0 && f.bw == 0:
		return nil, fmt.Errorf("%s needs a Q, or BW Oct", kind)
	}
	if f.shelf() && f.q == 0 && f.slope == 0 {
		f.slope = 0.9 // and then Fc is the centre, for LS and HS too
	} else {
		f.corner = t.corner
	}
	if f.q == 0 && f.bw == 0 {
		f.q = t.q
	}
	return f, nil
}

// openText makes a correction of a text file. The files it names must be in its
// folder.
func openText(dir, name string, raw []byte, rate int) (*Bundle, error) {
	t := &texts{}
	if err := t.main(dir, name, raw, []int{0, 1}); err != nil {
		return nil, err
	}
	return t.bundle(rate)
}

// bundle makes the filters for a sample rate.
func (t *texts) bundle(rate int) (b *Bundle, err error) {
	if more := len(t.ignored) - maxListed; more > 0 {
		t.ignored = append(t.ignored[:maxListed], fmt.Sprintf("And %d more lines", more))
	}
	b = &Bundle{Kind: Text, Originals: t.originals, Ignored: t.ignored, AnyRate: true}
	own := t.own
	if rate == 0 {
		rate = cmp.Or(own, 48000)
	}
	if own == 0 {
		own = rate
	} else if own != rate {
		b.Converted = own
	}
	labels := []string{"the left side", "the right side"}
	if t.pair {
		labels = []string{clean(t.mains[0]), clean(t.mains[1])}
	}
	var sides [2]side
	for i := range sides {
		if i == 1 && t.sides[1].same(t.sides[0]) {
			sides[1] = sides[0]
			break
		}
		if sides[i], err = t.sides[i].side(rate, own, t.wavs); err != nil {
			return nil, err
		}
		if err := checkLevel(labels[i], sides[i].taps); err != nil {
			return nil, err
		}
	}
	b.Profile = made(rate, sides)
	left, right := t.sides[0].describe(t.wavs, sides[0].delay, rate), t.sides[1].describe(t.wavs, sides[1].delay, rate)
	switch {
	case t.pair: // by name, so that it stays true when the user swaps them
		b.Facts = []string{labels[0] + ": " + left, labels[1] + ": " + right}
	case t.sides[0].same(t.sides[1]):
		b.Facts = []string{"Both sides: " + left}
	default:
		b.Facts = []string{"Left: " + left, "Right: " + right}
	}
	if t.dots > 0 {
		if t.dots > 1 {
			t.dot += fmt.Sprintf(", and %d more like it", t.dots-1)
		}
		b.Facts = append(b.Facts, t.dot)
	}
	if t.samples != "" && t.own == 0 { // with WAV files, it keeps its time
		b.AnyRate = false
		b.Facts = append(b.Facts, t.samples+": a delay in samples lasts another time at another sample rate")
	}
	return b, nil
}

func (c chain) same(d chain) bool {
	return c.preamp == d.preamp && slices.Equal(c.filters, d.filters) && slices.Equal(c.files, d.files) && slices.Equal(c.delays, d.delays) &&
		slices.Equal(c.from, d.from) && slices.EqualFunc(c.curves, d.curves, func(a, b curve) bool { return a.place == b.place })
}

// side makes the FIR and the delay for a sample rate. own is that of the WAV
// files, which are converted if it is another one.
func (c chain) side(rate, own int, wavs map[string][][]float64) (s side, err error) {
	if s.taps, err = fir(c.filters, rate); err != nil {
		return s, err
	}
	if len(c.files) > 0 {
		all := []float64{1}
		for _, f := range c.files {
			channels := wavs[f.name]
			if all = convolve(all, channels[f.channel%len(channels)]); len(all) > 2*maxSeconds*own {
				return s, lineError(f.place, "all files together are too long")
			}
		}
		if own != rate {
			if all, err = converted(all, own, rate, 0); err != nil {
				return s, err
			}
		}
		if s.taps = convolve(s.taps, all); len(s.taps) > 2*maxMade {
			return s, lineError(c.files[0].place, "the files and the filters together are too long")
		}
	} else {
		s.room = Room(own, rate) // as late as the other side
	}
	if len(c.curves) > 0 {
		taps, err := curveFIR(c.curves, rate)
		if err != nil {
			return s, err
		}
		s.taps = convolve(s.taps, taps)
	}
	s.taps = convolve(s.taps, []float64{factor(c.preamp)})
	for _, d := range c.delays {
		if d.ms {
			d.value *= float64(rate) / 1000
		} else {
			d.value *= float64(rate) / float64(own)
		}
		if s.delay += int(math.Floor(d.value + 0.5)); s.delay > maxDelay*rate {
			return s, fmt.Errorf("the delay is longer than %d seconds", maxDelay)
		}
	}
	if d := s.delay + s.room; d > maxDelaySamples {
		return s, tooLate(float64(d), rate)
	}
	return s, nil
}

var fullPath = regexp.MustCompile(`^([A-Za-z]:|[\\/])`)

// beside reads a file next to the text file: another text, or a WAV file. The
// system itself refuses a path that leaves the folder, also through a symbolic
// link.
func beside(dir, name string, text bool) (o Original, err error) {
	what, limit := "WAV file", int64(maxWavBytes)
	if text {
		what, limit = "file", maxTextBytes
	}
	if fullPath.MatchString(name) {
		return o, fmt.Errorf("%s is a full path. Put the %s in the folder of the text file, and write the line with only its name", clean(name), what)
	}
	o.Name = filepath.ToSlash(filepath.Clean(strings.ReplaceAll(name, `\`, "/")))
	// An included file is copied and its lines are shown, so it cannot be just
	// any file of the user.
	if text && filepath.IsLocal(o.Name) && !isText(o.Name) {
		return o, fmt.Errorf("%s is not a .txt file", clean(name))
	}
	o.Data, err = readIn(dir, o.Name, limit)
	if errors.Is(err, os.ErrNotExist) {
		err = fmt.Errorf("%s does not exist in the folder of the text file", clean(name))
	} else if errors.Is(err, errOutside) {
		err = outside(name, "the text file", err)
	}
	return o, err
}

var (
	errOutside = errors.New("outside the folder")
	errLink    = fmt.Errorf("%w: it is a link that leads out of it, or that has a full path. Put the file itself in the folder", errOutside)
)

// outside is errOutside or errLink for the user.
func outside(name, of string, err error) error {
	return fmt.Errorf("%s is outside the folder of %s%s", clean(name), of, strings.TrimPrefix(err.Error(), errOutside.Error()))
}

// readIn reads a file in a folder or below it. The system itself refuses a path
// that leaves the folder, also through a symbolic link.
func readIn(dir, name string, limit int64) ([]byte, error) {
	if !filepath.IsLocal(name) {
		return nil, errOutside
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil && strings.Contains(err.Error(), "escapes") {
		return nil, errLink
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	return readAll(f, limit)
}

func milliseconds(v float64) string {
	if v >= 100 { // %g would write 4e+03
		return fmt.Sprintf("%.0f ms", v)
	}
	return fmt.Sprintf("%.2g ms", v)
}

// describe tells what a side gets. The delay is in ms, for a sample rate.
func (c chain) describe(wavs map[string][][]float64, delay int, rate int) string {
	var parts []string
	if n := len(c.filters); n == 1 {
		parts = append(parts, "1 filter")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d filters", n))
	}
	for _, f := range c.files {
		name := clean(f.name)
		if n := len(wavs[f.name]); n > 1 {
			name = fmt.Sprintf("%s, channel %d", name, f.channel%n+1)
		}
		parts = append(parts, name)
	}
	for _, g := range c.curves {
		if n := len(g.points); n == 1 {
			parts = append(parts, "curve with 1 point")
		} else {
			parts = append(parts, fmt.Sprintf("curve with %d points", n))
		}
	}
	if c.preamp != 0 {
		parts = append(parts, fmt.Sprintf("volume %+.3g dB", c.preamp))
	}
	if delay > 0 {
		parts = append(parts, "delay "+milliseconds(float64(delay)/float64(rate)*1000))
	}
	if len(c.from) > 0 {
		parts = append(parts, "with "+list(c.from))
	}
	if len(parts) == 0 {
		return "no change"
	}
	return strings.Join(parts, ", ")
}
