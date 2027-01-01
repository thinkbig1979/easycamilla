package generator

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"easycamilla/internal/analysis"
	"easycamilla/internal/importer"
)

func TestBypassIsNeverLouderThanTheOriginal(t *testing.T) {
	for _, c := range []struct{ trim, att, offset, want float64 }{
		{-10, 0, 2, -8}, {-3, 0, 6, 0}, {4, -6, 0, 4}, {4, -6, 6, 6},
	} {
		if got := BypassGain(analysis.Result{Trim: c.trim, Attenuation: c.att}, Options{BypassOffset: c.offset}); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestConfig(t *testing.T) {
	chain := func(n string) []importer.Filter {
		return []importer.Filter{{Name: n, Path: "/" + n + ".wav", Taps: []float64{1}}, {Name: n + "_delay", Delay: 7}}
	}
	p := &importer.Profile{Rate: 48000, Channels: [][]importer.Filter{chain("channel_FL"), chain("channel_FR")}}
	b, err := Config(p, analysis.Result{Attenuation: -2, Trim: -5, AlignSamples: 99}, Options{RampMs: 40, ChunkSize: 1024})
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Devices  map[string]any
		Filters  map[string]struct{ Parameters map[string]any }
		Pipeline []struct {
			Name     string
			Channels []int
			Names    []string
		}
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if c.Devices["volume_limit"] != 0. {
		t.Error("volume limit is not 0 dB")
	}
	// The gain of both paths, the delay, and a ramped fader at the end of every channel.
	for name, want := range map[string]any{"app_headroom/gain": -2., "app_trim/gain": -5., "app_align/delay": 99.,
		"app_filtered/ramp_time": 40., "app_bypass/ramp_time": 40., "app_filtered/fader": "Aux1", "app_bypass/fader": "Aux2", "channel_FR_delay/delay": 7.} {
		dir, key := filepath.Split(name)
		if got := c.Filters[filepath.Clean(dir)].Parameters[key]; got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	last := map[int]string{}
	for _, s := range c.Pipeline {
		for _, ch := range s.Channels {
			last[ch] = s.Names[len(s.Names)-1]
		}
	}
	for ch, want := range []string{"app_filtered", "app_filtered", "app_bypass", "app_bypass"} {
		if last[ch] != want {
			t.Errorf("channel %d ends with %s", ch, last[ch])
		}
	}
	// The engine itself must accept it, apart from the files that do not exist.
	bin, err := exec.LookPath("camilladsp")
	if err != nil {
		t.Skip("camilladsp not installed")
	}
	for _, ch := range p.Channels {
		ch[0].Path, _ = filepath.Abs("testdata/unit.wav")
	}
	b, _ = Config(p, analysis.Result{}, Options{RampMs: 40, ChunkSize: 1024})
	file := filepath.Join(t.TempDir(), "c.yml")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "--check", file).CombinedOutput(); err != nil {
		t.Errorf("rejected: %s", out)
	}
}
