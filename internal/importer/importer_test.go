package importer

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wav(rate int, v ...float32) []byte {
	var b bytes.Buffer
	w := func(x any) { binary.Write(&b, binary.LittleEndian, x) }
	b.WriteString("RIFF")
	w(uint32(36 + 4*len(v)))
	b.WriteString("WAVEfmt ")
	for _, x := range []any{uint32(16), uint16(3), uint16(1), uint32(rate), uint32(rate * 4), uint16(4), uint16(32)} {
		w(x)
	}
	b.WriteString("data")
	w(uint32(4 * len(v)))
	w(v)
	return b.Bytes()
}

// The layout Cavern writes, including the old "channel" field.
const cavern = `filters:
  channel_FL:
    type: Conv
    parameters:
      type: Wav
      filename: r FL.wav
  channel_FR:
    type: Conv
    parameters:
      type: Wav
      filename: r FR.wav
  channel_FR_delay:
    type: Delay
    parameters:
      delay: 12
      unit: samples
      subsample: false
pipeline:
  - type: Filter
    channel: 0
    names:
      - channel_FL
  - type: Filter
    channel: 1
    names:
      - channel_FR
      - channel_FR_delay
`

func write(t *testing.T, yml string, fl, fr []byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, b := range map[string][]byte{"r.yml": []byte(yml), "r FL.wav": fl, "r FR.wav": fr} {
		if b != nil {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestLoadCavernExport(t *testing.T) {
	ok := wav(48000, 0.5, 0.25)
	for _, yml := range []string{cavern, strings.NewReplacer("channel: 0", "channels: [0]", "channel: 1", "channels: [1]").Replace(cavern)} {
		p, err := Load(write(t, yml, ok, ok))
		if err != nil {
			t.Fatal(err)
		}
		if p.Rate != 48000 || len(p.Channels) != 2 || len(p.Channels[1]) != 2 || p.Channels[1][1].Delay != 12 || p.Channels[0][0].Taps[1] != 0.25 || len(p.Warnings) != 0 {
			t.Fatalf("unexpected profile: %+v", p)
		}
	}
}

func TestLoadRejects(t *testing.T) {
	ok := wav(48000, 0.5, 0.25)
	nan := float32(math.NaN())
	for name, c := range map[string]struct {
		yml    string
		fl, fr []byte
		want   string
	}{
		"missing wav":     {cavern, ok, nil, "no such file"},
		"cut off wav":     {cavern, ok[:len(ok)-3], ok, "cut off"},
		"not a wav":       {cavern, []byte("hello"), ok, "not a WAV"},
		"NaN":             {cavern, wav(48000, 1, nan), ok, "not a valid number"},
		"silent":          {cavern, wav(48000, 0, 0), ok, "all zeros"},
		"no samples":      {cavern, wav(48000), ok, "empty"},
		"two data chunks": {cavern, append(bytes.Clone(ok), ok[36:]...), ok, "more than one"},
		"padded samples":  {cavern, func() []byte { b := bytes.Clone(ok); b[32] = 8; return b }(), ok, "padded"},
		"two documents":   {cavern + "---\npipeline: []\n", ok, ok, "more than one document"},
		"channel 0.7":     {strings.Replace(cavern, "channel: 0", "channel: 0.7", 1), ok, ok, "exactly"},
		"endless delay":   {strings.Replace(cavern, "delay: 12", "delay: .inf", 1), ok, ok, "not supported"},
		"swapped files":   {strings.NewReplacer("r FL", "r FR", "r FR", "r FL").Replace(cavern), ok, ok, "swapped"},
		"mixed rates":     {cavern, wav(44100, 1), ok, "different sample rates"},
		"swapped":         {strings.NewReplacer("channel: 0", "channel: 1", "channel: 1", "channel: 0").Replace(cavern), ok, ok, "swapped"},
		"unknown field":   {cavern + "mixers: {}\n", ok, ok, "exactly"},
		"bypassed step":   {cavern + "    bypassed: true\n", ok, ok, "exactly"},
		"unknown filter":  {strings.Replace(cavern, "type: Delay", "type: Limiter", 1), ok, ok, "not supported"},
		"undefined name":  {strings.Replace(cavern, "- channel_FL", "- other", 1), ok, ok, "not defined"},
		"negative index":  {strings.Replace(cavern, "channel: 0", "channel: -1", 1), ok, ok, "invalid channel"},
		"no pipeline":     {strings.Split(cavern, "pipeline:")[0], ok, ok, "applies no filters"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(write(t, c.yml, c.fl, c.fr)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}
