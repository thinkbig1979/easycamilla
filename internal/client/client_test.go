package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easycamilla/internal/fakeaudio"
	"easycamilla/internal/importer"
)

func TestMain(m *testing.M) { fakeaudio.Main(m) }

// A filter for another sample rate cannot be applied. The import says so first.
func TestAnotherRateIsToldAtTheImport(t *testing.T) {
	a := fakeaudio.New(t)
	a.Change(func(s *fakeaudio.State) { s.Rate = 48000 })
	dir := t.TempDir()
	c := &Client{}
	// One tap of 1, as 32-bit float, mono.
	wav := "RIFF\x28\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x03\x00\x01\x00\x44\xac\x00\x00\x10\xb1\x02\x00\x04\x00\x20\x00data\x04\x00\x00\x00\x00\x00\x80\x3f"
	for name, s := range map[string]string{"a.wav": wav, "conv.txt": "Convolution: a.wav", "eq.txt": "Preamp: -3 dB"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string][]string{
		"a.wav":    {"for 44.1 kHz", "runs at 48 kHz", "cannot be applied", "text file with EQ filters", "every rate"},
		"conv.txt": {"for 44.1 kHz", "runs at 48 kHz", "cannot be applied"},
		"eq.txt":   nil,
	} {
		v, err := c.Check(importer.Source{Paths: []string{filepath.Join(dir, name)}, Both: name == "a.wav"})
		if err != nil {
			t.Fatal(err)
		}
		if all := strings.Join(v.Warnings, "|"); len(v.Warnings) != min(1, len(want)) {
			t.Errorf("%s: %q", name, v.Warnings)
		} else {
			for _, w := range want {
				if !strings.Contains(all, w) {
					t.Errorf("%s: %q does not say %q", name, all, w)
				}
			}
		}
	}
	a.Change(func(s *fakeaudio.State) { s.Rate = 44100 })
	if v, err := c.Check(importer.Source{Paths: []string{filepath.Join(dir, "a.wav")}, Both: true}); err != nil || len(v.Warnings) != 0 {
		t.Errorf("the right rate: %q, %v", v.Warnings, err)
	}
}
