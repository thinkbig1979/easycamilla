package client

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"easycamilla/internal/fakeaudio"
	"easycamilla/internal/importer"
)

func TestMain(m *testing.M) { fakeaudio.Main(m) }

// The import tells that WAV filters are converted. It is no reason not to apply.
func TestTheImportTellsOfAConversion(t *testing.T) {
	a := fakeaudio.New(t)
	a.Change(func(s *fakeaudio.State) { s.Rate = 48000 })
	dir := t.TempDir()
	c := &Client{}
	// One tap of 1, as 32-bit float, mono.
	wav := "RIFF\x28\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x03\x00\x01\x00\x44\xac\x00\x00\x10\xb1\x02\x00\x04\x00\x20\x00data\x04\x00\x00\x00\x00\x00\x80\x3f"
	for name, s := range map[string]string{"a.wav": wav, "conv.txt": "Convolution: a.wav", "eq.txt": "Preamp: -3 dB", "off.txt": "# Preamp: -3 dB"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	note := "WAV filters converted from 44.1 to 48 kHz, the rate of your system"
	for name, want := range map[string]string{"a.wav": note, "conv.txt": note, "eq.txt": "Works at every sample rate"} {
		v, err := c.Check(importer.Source{Paths: []string{filepath.Join(dir, name)}, Both: name == "a.wav"})
		if err != nil || len(v.Warnings) != 0 || !slices.Contains(v.Facts, want) {
			t.Errorf("%s: %q, %q, %v", name, v.Facts, v.Warnings, err)
		}
	}
	if v, err := c.Check(importer.Source{Paths: []string{filepath.Join(dir, "a.wav"), filepath.Join(dir, "off.txt")}, Both: true}); err != nil || !slices.Equal(v.Unused, []string{"off.txt: all its filters are switched off"}) {
		t.Errorf("a file that is not used: %q, %v", v.Unused, err)
	}
	a.Change(func(s *fakeaudio.State) { s.Rate = 44100 })
	if v, err := c.Check(importer.Source{Paths: []string{filepath.Join(dir, "a.wav")}, Both: true}); err != nil || slices.Contains(v.Facts, note) || !slices.Contains(v.Facts, "FIR filters for 44.1 kHz, all files are complete") {
		t.Errorf("the right rate: %q, %v", v.Facts, err)
	}
}
