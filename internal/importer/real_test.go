package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// realFiles are files from other programs that may not be in this repository.
// REAL_FILTERS is the folder that holds them.
func realFiles(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv("REAL_FILTERS")
	if dir == "" {
		t.Skip("REAL_FILTERS is not set")
	}
	return filepath.Join(dir, name)
}

func TestRealWavs(t *testing.T) {
	b, err := Open(Source{Paths: []string{realFiles(t, "ash/mono.wav")}})
	if err != nil || !b.AskBoth || b.Rate != 44100 || len(b.Channels[0][0].Taps) != 1024 {
		t.Errorf("%+v, %v", b, err)
	}
	b, err = Open(Source{Paths: []string{realFiles(t, "ash/stereo.wav")}})
	if err != nil || b.AskBoth || b.Ask || len(b.Channels[1][0].Taps) != 1024 {
		t.Errorf("%+v, %v", b, err)
	}
	if _, err := Open(Source{Paths: []string{realFiles(t, "78curves/RIAA.csv")}}); err == nil {
		t.Error("imports a table")
	}
}

func TestRealTexts(t *testing.T) {
	for name, want := range map[string]string{
		"78curves/config.txt":          "no filter is switched on in this file",
		"ash/convolution-template.txt": "with only its name",
	} {
		if _, err := Open(Source{Paths: []string{realFiles(t, name)}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		} else {
			t.Log(err)
		}
	}
}
