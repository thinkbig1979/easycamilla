// Package importer reads the CamillaDSP export of Cavern QuickEQ. It is strict:
// anything it cannot carry over exactly is an error.
package importer

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

// Filter is one filter of a channel: an FIR, or a delay in samples.
type Filter struct {
	Name  string
	Path  string // absolute path of the WAV, empty for a delay
	Taps  []float64
	Delay float64
}

// Profile holds the filters per channel, in processing order.
type Profile struct {
	Name     string
	File     string // absolute path of the .yml
	Rate     int
	Channels [][]Filter
	Warnings []string
}

// index is a channel number. The YAML library would round 0.7 to 0.
type index int

func (i *index) UnmarshalYAML(b []byte) error {
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	*i = index(n)
	return err
}

type export struct {
	Filters map[string]struct {
		Type       string `yaml:"type"`
		Parameters struct {
			Type      string   `yaml:"type"`
			Filename  string   `yaml:"filename"`
			Channel   index    `yaml:"channel"`
			Delay     *float64 `yaml:"delay"`
			Unit      string   `yaml:"unit"`
			Subsample bool     `yaml:"subsample"`
		} `yaml:"parameters"`
	} `yaml:"filters"`
	Pipeline []struct {
		Type     string   `yaml:"type"`
		Channel  *index   `yaml:"channel"`  // CamillaDSP 2 and older, and Cavern
		Channels []index  `yaml:"channels"` // CamillaDSP 3 and newer
		Names    []string `yaml:"names"`
	} `yaml:"pipeline"`
}

const maxChannels = 16

var labels = map[string]int{"FL": 0, "FR": 1}

// Load reads an export: the .yml file, or a folder that holds exactly one.
func Load(path string) (*Profile, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		var found []string
		for _, e := range entries {
			if x := strings.ToLower(filepath.Ext(e.Name())); x == ".yml" || x == ".yaml" {
				found = append(found, e.Name())
			}
		}
		if len(found) != 1 {
			return nil, fmt.Errorf("expected one .yml file in %s, found %d", path, len(found))
		}
		path = filepath.Join(path, found[0])
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ex export
	dec := yaml.NewDecoder(bytes.NewReader(raw), yaml.Strict())
	if err := dec.Decode(&ex); err != nil {
		return nil, fmt.Errorf("cannot import %s exactly: %w", filepath.Base(path), err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("cannot import %s exactly: it holds more than one document", filepath.Base(path))
	}
	dir := filepath.Dir(path)
	p := &Profile{Name: filepath.Base(dir), File: path}
	if len(ex.Pipeline) == 0 {
		return nil, fmt.Errorf("%s applies no filters", filepath.Base(path))
	}
	for i, step := range ex.Pipeline {
		if step.Type != "Filter" {
			return nil, fmt.Errorf("pipeline step %d: type %q is not supported", i+1, step.Type)
		}
		channels := step.Channels
		if step.Channel != nil {
			if channels != nil {
				return nil, fmt.Errorf("pipeline step %d has both channel and channels", i+1)
			}
			channels = []index{*step.Channel}
		}
		if len(channels) == 0 || len(step.Names) == 0 {
			return nil, fmt.Errorf("pipeline step %d has no channels or no filters", i+1)
		}
		for _, ch := range channels {
			if ch < 0 || ch >= maxChannels {
				return nil, fmt.Errorf("pipeline step %d: invalid channel %d", i+1, ch)
			}
			for len(p.Channels) <= int(ch) {
				p.Channels = append(p.Channels, nil)
			}
			for _, name := range step.Names {
				def, ok := ex.Filters[name]
				if !ok {
					return nil, fmt.Errorf("pipeline uses filter %q, which is not defined", name)
				}
				f := Filter{Name: name}
				q := def.Parameters
				switch {
				case def.Type == "Conv" && q.Type == "Wav" && q.Delay == nil:
					f.Path = q.Filename
					if !filepath.IsAbs(f.Path) {
						f.Path = filepath.Join(dir, f.Path)
					}
					if q.Channel != 0 {
						return nil, fmt.Errorf("filter %q uses channel %d of its WAV, only mono files are supported", name, q.Channel)
					}
					var rate int
					if f.Taps, rate, err = readWav(f.Path, 0); err != nil {
						return nil, fmt.Errorf("filter %q: %w", name, err)
					}
					if p.Rate != 0 && p.Rate != rate {
						return nil, fmt.Errorf("filters have different sample rates: %d and %d Hz", p.Rate, rate)
					}
					p.Rate = rate
				case def.Type == "Delay" && q.Delay != nil && *q.Delay >= 0 && *q.Delay <= 1e6 && q.Unit == "samples" && !q.Subsample && q.Filename == "":
					f.Delay = *q.Delay
				default:
					return nil, fmt.Errorf("filter %q (%s %s) is not supported", name, def.Type, q.Type)
				}
				p.Channels[ch] = append(p.Channels[ch], f)
			}
		}
	}
	if p.Rate == 0 {
		return nil, fmt.Errorf("%s contains no FIR filter", filepath.Base(path))
	}
	used := map[string]bool{}
	for ch, filters := range p.Channels {
		if len(filters) == 0 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("channel %d has no filter", ch))
		}
		for _, f := range filters {
			used[f.Name] = true
			label, _ := strings.CutPrefix(f.Name, "channel_")
			if want, known := labels[label]; known && want != ch {
				return nil, fmt.Errorf("filter %q is assigned to channel %d, expected %d: left and right may be swapped", f.Name, ch, want)
			}
			stem := strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path))
			if other, known := labels[stem[strings.LastIndex(stem, " ")+1:]]; known && f.Path != "" && other != ch {
				return nil, fmt.Errorf("filter %q on channel %d uses %s: left and right may be swapped", f.Name, ch, filepath.Base(f.Path))
			}
		}
	}
	var unused []string
	for name := range ex.Filters {
		if !used[name] {
			unused = append(unused, name)
		}
	}
	slices.Sort(unused)
	for _, name := range unused {
		p.Warnings = append(p.Warnings, fmt.Sprintf("filter %q is defined but not used", name))
	}
	return p, nil
}
