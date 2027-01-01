package library

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func export(t *testing.T, gain float32) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Laptop desk")
	var b bytes.Buffer
	b.WriteString("RIFF\x28\x00\x00\x00WAVEfmt ")
	for _, x := range []any{uint32(16), uint16(3), uint16(1), uint32(48000), uint32(192000), uint16(4), uint16(32)} {
		binary.Write(&b, binary.LittleEndian, x)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(4))
	binary.Write(&b, binary.LittleEndian, gain)
	yml := "filters:\n  a:\n    type: Conv\n    parameters:\n      type: Wav\n      filename: a b.wav\npipeline:\n  - type: Filter\n    channels: [0, 1]\n    names: [a]\n"
	put(t, filepath.Join(dir, "r.yml"), []byte(yml))
	put(t, filepath.Join(dir, "a b.wav"), b.Bytes())
	return dir
}

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T) *Library {
	t.Helper()
	l, err := Open(filepath.Join(t.TempDir(), "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func gain(t *testing.T, l *Library, id string, version int) float64 {
	t.Helper()
	p, _, err := l.Load(id, version)
	if err != nil {
		t.Fatal(err)
	}
	return p.Channels[1][0].Taps[0]
}

func TestVersions(t *testing.T) {
	l, src := open(t), export(t, .5)
	e, err := l.Import(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "laptop-desk" || e.Name != "Laptop desk" || e.Current != 1 {
		t.Fatalf("%+v", e)
	}
	if err := os.RemoveAll(src); err != nil { // the copy must not need the original
		t.Fatal(err)
	}
	if e, err = l.Reimport(e.ID, export(t, .25)); err != nil || e.Current != 2 {
		t.Fatal(e, err)
	}
	if a, b := gain(t, l, e.ID, 0), gain(t, l, e.ID, 1); a != .25 || b != .5 {
		t.Errorf("current %v, version 1 %v", a, b)
	}
	if _, err := l.Use(e.ID, 1); err != nil || gain(t, l, e.ID, 0) != .5 {
		t.Error("version 1 is not current", err)
	}
	if _, err := l.Use(e.ID, 3); err == nil {
		t.Error("unknown version accepted")
	}
	// A failed reimport changes nothing.
	if _, err := l.Reimport(e.ID, t.TempDir()); err == nil {
		t.Error("empty folder accepted")
	}
	if got, _ := l.Find("LAPTOP desk"); got.Current != 1 || len(got.Versions) != 2 {
		t.Errorf("%+v", got)
	}
}

func TestSameNameGetsItsOwnProfile(t *testing.T) {
	l := open(t)
	a, err1 := l.Import(export(t, .5), "Desk / left")
	b, err2 := l.Import(export(t, .25), "Desk / left")
	if err1 != nil || err2 != nil || a.ID != "desk-left" || b.ID != "desk-left-2" {
		t.Fatal(a.ID, b.ID, err1, err2)
	}
	if _, err := l.Find("Desk / left"); err == nil {
		t.Error("ambiguous name accepted")
	}
	if err := l.Rename(b.ID, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := l.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := l.List(); err != nil || len(list) != 1 || list[0].Name != "Other" {
		t.Error(list, err)
	}
}

func TestLoadRefusesChangedFiles(t *testing.T) {
	l := open(t)
	e, err := l.Import(export(t, .5), "")
	if err != nil {
		t.Fatal(err)
	}
	wav := filepath.Join(l.dir, e.ID, "v1", "a b.wav")
	b, _ := os.ReadFile(wav)
	b[len(b)-1] ^= 1
	put(t, wav, b)
	if _, _, err := l.Load(e.ID, 0); err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Error(err)
	}
}

func TestPathsCannotLeaveTheLibrary(t *testing.T) {
	l := open(t)
	for _, id := range []string{"", ".", "..", "../x", "a/b", "/etc"} {
		if err := l.Remove(id); err == nil {
			t.Errorf("removed %q", id)
		}
	}
	src := export(t, .5)
	yml, _ := os.ReadFile(filepath.Join(src, "r.yml"))
	put(t, filepath.Join(src, "r.yml"), bytes.Replace(yml, []byte("a b.wav"), []byte("../a b.wav"), 1))
	if err := os.Rename(filepath.Join(src, "a b.wav"), filepath.Join(filepath.Dir(src), "a b.wav")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Import(src, "x"); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Error(err)
	}
	if list, _ := l.List(); len(list) != 0 {
		t.Error("a failed import left a profile behind")
	}
}
