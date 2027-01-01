package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bankai-tensei/gowaku/gowakutest"
	"github.com/bankai-tensei/gowaku/input"

	"easycamilla/internal/client"
	"easycamilla/internal/daemon"
	"easycamilla/internal/engine"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
)

// fake is a small working core.
type fake struct {
	status   daemon.Status
	list     []library.Entry
	log      []string
	confirm  string // question of the next requests, until this figure is confirmed
	louder   float64
	fail     error // of every request
	noEngine bool
	auto     bool
	preview  client.Preview
}

func (f *fake) add(format string, a ...any) { f.log = append(f.log, fmt.Sprintf(format, a...)) }

func (f *fake) Status() (daemon.Status, error) { return f.status, nil }
func (f *fake) Outputs() ([]system.Output, error) {
	return []system.Output{{Name: "a__Speaker__sink", Label: "Speaker", Stereo: true}, {Name: "pro", Label: "Studio interface"}, {Name: "51", Label: "Surround", Channels: 6}, {Name: "usb", Label: "USB DAC", Stereo: true, Muted: true}}, nil
}
func (f *fake) Restore() (string, error) {
	f.add("restore")
	f.status.Silent, f.status.Fix = "", ""
	return "a__Speaker__sink", nil
}
func (f *fake) TestTone(right bool) error      { f.add("tone right=%v", right); return nil }
func (f *fake) List() ([]library.Entry, error) { return slices.Clone(f.list), nil }
func (f *fake) Call(q daemon.Request) (daemon.Response, error) {
	if f.fail != nil {
		return daemon.Response{}, f.fail
	}
	if f.confirm != "" && (q.Confirmed == nil || q.Confirmed.Sound != f.louder) {
		return daemon.Response{Confirm: f.confirm, Louder: daemon.Louder{Sound: f.louder}}, nil
	}
	f.confirm = ""
	if q.Output != nil {
		f.add("output %s", *q.Output)
		f.status.Output = *q.Output
		return daemon.Response{}, nil
	}
	f.add("%s %s%s", q.Op, q.Profile.ID, q.Path)
	switch q.Op {
	case "apply", "start":
		id := q.Profile.ID
		if q.Op == "start" {
			id = f.status.Last.ID
		}
		f.status = daemon.Status{Status: session.Status{State: session.Running, Path: engine.Filtered, InUse: true, Output: "a__Speaker__sink"}, Profile: &daemon.Ref{ID: id, Version: 2}, Last: &daemon.Ref{ID: id, Version: 2}, Name: id, BypassGain: -10.2}
	case "switch":
		f.status.Path = q.Path
	case "off":
		f.status = daemon.Status{Status: session.Status{State: session.Stopped}, Last: f.status.Last}
	}
	return daemon.Response{}, nil
}
func (f *fake) Check(path string) (client.Preview, error) {
	f.add("check %s", path)
	return f.preview, f.fail
}
func (f *fake) Import(path, name string) (library.Entry, error) {
	f.add("import %s as %s", path, name)
	e := library.Entry{ID: "new", Name: name, Current: 1, Versions: []library.Version{{Number: 1, Rate: 48000, Channels: 2, Imported: time.Now()}}}
	f.list = append(f.list, e)
	return e, nil
}
func (f *fake) Reimport(id, path string) (library.Entry, error) {
	f.add("reimport %s %s", id, path)
	return f.list[0], nil
}
func (f *fake) Use(id string, v int) (library.Entry, error) {
	f.add("use %s %d", id, v)
	return f.list[0], nil
}
func (f *fake) Rename(id, name string) error { f.add("rename %s %s", id, name); return nil }
func (f *fake) Remove(id string) error       { f.add("remove %s", id); f.list = f.list[1:]; return nil }
func (f *fake) Doctor() ([]system.Finding, error) {
	return []system.Finding{{What: "Command pactl", OK: true}, {What: "CamillaDSP", OK: !f.noEngine, Engine: true}}, nil
}
func (f *fake) InstallEngine() error       { f.add("install"); f.noEngine = false; return nil }
func (f *fake) Autostart() bool            { return f.auto }
func (f *fake) SetAutostart(on bool) error { f.add("autostart %v", on); f.auto = on; return nil }

func profiles(ids ...string) (list []library.Entry) {
	for _, id := range ids {
		list = append(list, library.Entry{ID: id, Name: "Profile " + id, Current: 2, Versions: []library.Version{{Number: 1, Rate: 48000, Channels: 2}, {Number: 2, Rate: 48000, Channels: 2}}})
	}
	return list
}

func start(t *testing.T, f *fake) *gowakutest.Tester {
	t.Helper()
	tt := gowakutest.New(t, App{Backend: f, Sync: true, Close: func() { f.add("close") }}, gowakutest.Options{Width: 680, Height: 640, Scale: 2})
	tt.Advance(time.Second)
	return tt
}

func tap(tt *gowakutest.Tester, labels ...string) {
	for _, l := range labels {
		tt.Tap(l)
		tt.Advance(time.Second)
	}
}

func (f *fake) expect(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(f.log, want) {
		t.Errorf("got  %q\nwant %q", f.log, want)
	}
	f.log = nil
}

func sees(t *testing.T, tt *gowakutest.Tester, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(tt.Dump(), s) {
			t.Errorf("%q is not on screen:\n%s", s, tt.Dump())
		}
	}
	for _, w := range tt.Warnings() {
		t.Error(w)
	}
}

func TestFromDropToSound(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "Laptop desk", Facts: []string{"Left: r FL.wav", "Right: r FR.wav"}}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x/r FL.wav", "/x/r.yml", "/x/r FR.wav")
	tt.Advance(time.Second)
	sees(t, tt, "Import these filters?", "Left: r FL.wav")
	shot(tt, "import")
	tt.Tap("Name")
	tt.Key(input.KeyA, input.ModControl)
	tt.Type("My f b desk") // f, b and Space are shortcuts, but not here
	tap(tt, "Import and apply")
	f.expect(t, "check /x/r.yml", "import /x/r.yml as My f b desk", "apply new")
	sees(t, tt, "Running", "Turn off")
	tt.Key(input.KeySpace, 0)
	tt.Key(input.KeyB, 0)
	f.expect(t, "switch ", "switch BYPASSED")
}

func TestExportThatCannotBeUsedIsNotApplied(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "x", Warnings: []string{"Only stereo can be used for now"}}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x")
	tt.Advance(time.Second)
	sees(t, tt, "Only stereo")
	if _, ok := tt.Find("Import and apply"); ok {
		t.Error("offers to apply")
	}
	tap(tt, "Import only")
	f.expect(t, "check /x", "import /x as x")
}

func TestLouderAsksFirst(t *testing.T) {
	f := &fake{list: profiles("a", "b")}
	_, _ = f.Call(daemon.Request{Op: "apply", Profile: daemon.Ref{ID: "a"}})
	f.log = nil
	tt := start(t, f)
	f.confirm, f.louder = "Without the filters, sound will be about 10 dB louder.", 10
	tap(tt, "Turn off")
	sees(t, tt, "10 dB louder", "Turn the volume down first")
	shot(tt, "louder")
	tap(tt, "Cancel")
	f.expect(t)
	// Somebody changes the filters while the question is open.
	tap(tt, "Turn off")
	f.confirm, f.louder = "Without the filters, sound will be about 36 dB louder.", 36
	tap(tt, "Continue")
	f.expect(t)
	sees(t, tt, "36 dB louder")
	tap(tt, "Continue")
	f.expect(t, "off ")
	sees(t, tt, "Last used: Profile a")
	tap(tt, "Turn on")
	f.expect(t, "start ")
}

func TestProfileMenu(t *testing.T) {
	f := &fake{list: profiles("a")}
	tt := start(t, f)
	tap(tt, "More")
	shot(tt, "menu")
	tap(tt, "Rename...")
	tt.Tap("Name")
	tt.Key(input.KeyA, input.ModControl)
	tt.Type("New")
	tt.Key(input.KeyEnter, 0)
	tt.Advance(time.Second)
	f.expect(t, "rename a New")
	tap(tt, "More", "Replace with a new export...")
	tt.FileDialog().Choose("/y/r.yml")
	tt.Advance(time.Second)
	f.expect(t, "reimport a /y/r.yml") // not active: nothing to apply
	tap(tt, "More", "Versions", "Version 1, 1 Jan 0001")
	f.expect(t, "use a 1")
	tap(tt, "More", "Remove...", "Cancel")
	f.expect(t)
	tap(tt, "More", "Remove...", "Remove")
	f.expect(t, "remove a")
	sees(t, tt, "Drop a Cavern export here")

	f = &fake{list: profiles("a")}
	_, _ = f.Call(daemon.Request{Op: "apply", Profile: daemon.Ref{ID: "a"}})
	f.log = nil
	tt = start(t, f)
	tap(tt, "More", "Versions", "Version 1, 1 Jan 0001")
	f.expect(t, "use a 1", "apply a")
}

func TestChooseAndTestTheOutput(t *testing.T) {
	f := &fake{list: profiles("a")}
	_, _ = f.Call(daemon.Request{Op: "apply", Profile: daemon.Ref{ID: "a"}})
	f.log = nil
	tt := start(t, f)
	sees(t, tt, "Output: Speaker")
	tap(tt, "Change", "Left, one beep", "Right, two beeps")
	f.expect(t, "tone right=false", "tone right=true")
	shot(tt, "output")
	tap(tt, "USB DAC")
	f.expect(t, "output usb")
	sees(t, tt, "This output is muted")
	tap(tt, "Studio interface (no left and right channel)", "Surround (6 channels, needs a stereo profile)")
	f.expect(t)
	tap(tt, "Close")
	sees(t, tt, "Output: USB DAC")
}

func TestSilenceHasAWayOut(t *testing.T) {
	f := &fake{list: profiles("a")}
	f.status = daemon.Status{Status: session.Status{State: session.Stopped}, Last: &daemon.Ref{ID: "a"}, Silent: "There is no sound, because x.", Fix: "restore"}
	tt := start(t, f)
	sees(t, tt, "There is no sound, because x.")
	tap(tt, "Restore")
	f.expect(t, "restore")
	sees(t, tt, "Speaker is muted. Turn the volume down, then unmute it.")
	if strings.Contains(tt.Dump(), "There is no sound") {
		t.Error("the notice stays")
	}
}

func TestSetupInstallsCamillaDSP(t *testing.T) {
	f := &fake{noEngine: true}
	tt := start(t, f)
	sees(t, tt, "This computer needs something first")
	tap(tt, "Show me")
	sees(t, tt, "Something is missing", "official page")
	shot(tt, "setup-missing")
	tap(tt, "Install CamillaDSP")
	f.expect(t, "install")
	sees(t, tt, "This computer is ready")
	tap(tt, "Turn the last profile on when I log in")
	f.expect(t, "autostart true")
	shot(tt, "setup-ready")
	tap(tt, "Close")
	if strings.Contains(tt.Dump(), "needs something first") {
		t.Error("the notice stays")
	}
}

func TestErrorsAreShown(t *testing.T) {
	f := &fake{list: profiles("a"), fail: errors.New("the filters are for 44100 Hz")}
	tt := start(t, f)
	tap(tt, "Apply")
	sees(t, tt, "That did not work", "The filters are for 44100 Hz")
	tap(tt, "Close")
	tt.DropFiles("Library", "/x/only.wav")
	tt.Advance(time.Second)
	sees(t, tt, ".yml file is missing")
}
