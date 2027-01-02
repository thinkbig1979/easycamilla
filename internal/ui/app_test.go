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
	"github.com/bankai-tensei/gowaku/semantics"

	"easycamilla/internal/client"
	"easycamilla/internal/daemon"
	"easycamilla/internal/engine"
	"easycamilla/internal/importer"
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
	fail     error  // of every request
	instead  string // the output to offer, because the chosen one is gone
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
	if f.instead != "" && q.Op != "set" {
		return daemon.Response{Instead: f.instead, Offer: "Speaker is not connected. Your sound now goes to USB DAC. Use the filters there?"}, errors.New("Speaker is not connected")
	}
	if q.Output != nil {
		f.instead = ""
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

// given is a source as the log shows it.
func given(src importer.Source) string {
	s := strings.Join(src.Paths, " + ")
	if src.Left != "" {
		s += " (left: " + src.Left + ")"
	}
	if src.Both {
		s += " (both)"
	}
	return s
}
func (f *fake) Check(src importer.Source) (client.Preview, error) {
	f.add("check %s", given(src))
	return f.preview, f.fail
}
func (f *fake) Import(src importer.Source, name string) (library.Entry, error) {
	f.add("import %s as %s", given(src), name)
	e := library.Entry{ID: "new", Name: name, Current: 1, Versions: []library.Version{{Number: 1, Rate: 48000, Channels: 2, Imported: time.Now()}}}
	f.list = append(f.list, e)
	return e, nil
}
func (f *fake) Reimport(id string, src importer.Source) (library.Entry, error) {
	f.add("reimport %s %s", id, given(src))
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
	f.expect(t, "check /x/r FL.wav + /x/r.yml + /x/r FR.wav", "import /x/r FL.wav + /x/r.yml + /x/r FR.wav as My f b desk", "apply new")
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
	tap(tt, "More", "Replace with a new version...")
	tt.FileDialog().Choose("/y/r.yml")
	tt.Advance(time.Second)
	f.expect(t, "check /y/r.yml", "reimport a /y/r.yml") // not active: nothing to apply
	tap(tt, "More", "Versions", "Version 1, 1 Jan 0001")
	f.expect(t, "use a 1")
	tap(tt, "More", "Remove...", "Cancel")
	f.expect(t)
	tap(tt, "More", "Remove...", "Remove")
	f.expect(t, "remove a")
	sees(t, tt, "Drop your correction here")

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

func TestOutputIsGone(t *testing.T) {
	f := &fake{list: profiles("a"), instead: "usb"}
	tt := start(t, f)
	tap(tt, "Apply")
	sees(t, tt, "Use another output?", "Your sound now goes to USB DAC. Use the filters there?")
	shot(tt, "output-gone")
	tap(tt, "Cancel")
	f.expect(t)
	tap(tt, "Apply", "Use USB DAC")
	f.expect(t, "output usb", "apply a")
	if strings.Contains(tt.Dump(), "That did not work") {
		t.Error("it is a question, not an error")
	}
}

// The desktop answers 1 to its Cancel button, and 2 if its window is closed.
// GoWaku takes only 1 as a cancel.
func TestClosingTheFileDialogIsNoError(t *testing.T) {
	f := &fake{}
	tt := start(t, f)
	tap(tt, "Import...")
	tt.FileDialog().Fail(errors.New("dbus: file chooser ended with 2"))
	tt.Advance(time.Second)
	f.expect(t)
	if strings.Contains(tt.Dump(), "That did not work") {
		t.Error("closing the file dialog is shown as an error")
	}
	tap(tt, "Import...")
	tt.FileDialog().Fail(errors.New("dbus: connection closed during the file chooser"))
	tt.Advance(time.Second)
	sees(t, tt, "That did not work", "connection closed")
}

func TestErrorsAreShown(t *testing.T) {
	f := &fake{list: profiles("a"), fail: errors.New("the filters are for 44100 Hz")}
	tt := start(t, f)
	tap(tt, "Apply")
	sees(t, tt, "That did not work", "The filters are for 44100 Hz")
	tap(tt, "Close")
	f.fail = errors.New("only.wav has one channel")
	tt.DropFiles("Library", "/x/only.wav")
	tt.Advance(time.Second)
	sees(t, tt, "Only.wav has one channel")
	tap(tt, "Close")
	// The list of a folder with several corrections, a line for each.
	f.fail = errors.New("there are 5 corrections here. Choose one file:\n- HD 600 FixedBandEQ.txt (every rate)\n- HD 600 GraphicEQ.txt (every rate)\n- HD 600 ParametricEQ.txt (every rate)\n- HD 600 minimum phase 44100Hz.wav (44.1 kHz)\n- HD 600 minimum phase 48000Hz.wav (48 kHz, the rate of your system)")
	tt.DropFiles("Library", "/x/HD 600")
	tt.Advance(time.Second)
	sees(t, tt, "There are 5 corrections here", "48 kHz, the rate of your system")
	shot(tt, "import-several")
}

func off(tt *gowakutest.Tester, label string) bool {
	n, ok := tt.Find(label)
	return ok && n.State&semantics.Disabled != 0
}

// What a text file does, and which of its lines do nothing.
func TestTextFile(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "HD 600", Kind: importer.Text, Facts: []string{"Both sides: 10 filters, volume -6.2 dB"}, Ignored: []string{"Line 1: Filter Settings file"}}}
	for i := range 40 {
		f.preview.Ignored = append(f.preview.Ignored, fmt.Sprintf("Line %d: Notes: remark %d", i+2, i))
	}
	tt := start(t, f)
	tap(tt, "Import...")
	if p := fmt.Sprint(tt.FileDialog().Options().Filters); !strings.Contains(p, "*.txt") || !strings.Contains(p, "*.wav") || !strings.Contains(p, "*.irs") {
		t.Errorf("the file dialog hides files: %s", p)
	}
	tt.FileDialog().Choose("/x/HD 600.txt")
	tt.Advance(time.Second)
	sees(t, tt, "Both sides: 10 filters", "41 lines do nothing", "Line 1: Filter Settings file")
	shot(tt, "import-text")
	tap(tt, "Import and apply") // still on screen
	f.expect(t, "check /x/HD 600.txt", "import /x/HD 600.txt as HD 600", "apply new")
}

// Clear names: the dialog shows which file goes where, and can swap them.
func TestSwapTheSides(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "Desk", Kind: importer.WAV, Sides: []string{"x L.wav", "x R.wav"}, Facts: []string{"WAV filters converted from 44.1 to 48 kHz, the rate of your system"}}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x/x L.wav", "/x/x R.wav")
	tt.Advance(time.Second)
	sees(t, tt, "Left: x L.wav", "Right: x R.wav")
	shot(tt, "import-wav")
	tap(tt, "Swap left and right")
	sees(t, tt, "Left: x R.wav", "Right: x L.wav")
	tap(tt, "Import only")
	f.expect(t, "check /x/x L.wav + /x/x R.wav", "import /x/x L.wav + /x/x R.wav (left: x R.wav) as Desk")
}

// Unclear names: no import without an answer.
func TestUnclearSidesAreAsked(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "Desk", Kind: importer.WAV, Sides: []string{"one.wav", "two.wav"}, Ask: true}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x/one.wav", "/x/two.wav")
	tt.Advance(time.Second)
	sees(t, tt, "Which filter is for the left speaker?")
	shot(tt, "import-sides")
	for _, b := range []string{"Import only", "Import and apply"} {
		if !off(tt, b) {
			t.Errorf("%s works without an answer", b)
		}
	}
	tap(tt, "two.wav")
	sees(t, tt, "Left: two.wav", "Right: one.wav")
	tap(tt, "Import and apply")
	f.expect(t, "check /x/one.wav + /x/two.wav", "import /x/one.wav + /x/two.wav (left: two.wav) as Desk", "apply new")
}

// Two text files, one per speaker. What each file does stays true after a swap.
func TestTwoTextFiles(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "Desk", Kind: importer.Text, Sides: []string{"Desk left.txt", "Desk right.txt"},
		Facts:   []string{"Desk left.txt: 19 filters", "Desk right.txt: 13 filters", "Works at every sample rate"},
		Ignored: []string{"Line 1 of Desk left.txt: Filter Settings file", "Line 3 of Desk left.txt: Room EQ V5.31.3", "Line 1 of Desk right.txt: Filter Settings file", "Line 3 of Desk right.txt: Room EQ V5.31.3"}}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x/Desk right.txt", "/x/Desk left.txt")
	tt.Advance(time.Second)
	sees(t, tt, "Left: Desk left.txt", "Right: Desk right.txt", "Desk left.txt: 19 filters", "Line 3 of Desk right.txt")
	shot(tt, "import-text-pair")
	if n, ok := tt.Find("Import and apply"); !ok || n.Rect.Y+n.Rect.H > 560 { // the smallest window
		t.Errorf("the dialog is too tall: %+v", n)
	}
	tap(tt, "Swap left and right")
	sees(t, tt, "Left: Desk right.txt", "Right: Desk left.txt", "Desk left.txt: 19 filters")
	tap(tt, "Import only")
	f.expect(t, "check /x/Desk right.txt + /x/Desk left.txt", "import /x/Desk right.txt + /x/Desk left.txt (left: Desk right.txt) as Desk")
}

// In the smallest window, everything can be reached.
func TestLongImportInASmallWindow(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "Desk", Kind: importer.Text, Ask: true, Sides: []string{"one.txt", "two.txt"},
		Facts: []string{"one.txt: 19 filters", "two.txt: 13 filters", "Works at every sample rate", "The filters make the sound 9 dB softer, bypass is matched to that", "Lowered by 3.0 dB to prevent overload"}}}
	for i := range 12 {
		f.preview.Ignored = append(f.preview.Ignored, fmt.Sprintf("Line %d of one.txt: Notes: x", i+1))
	}
	tt := gowakutest.New(t, App{Backend: f, Sync: true}, gowakutest.Options{Width: 560, Height: 560, Scale: 2})
	tt.Advance(time.Second)
	tt.DropFiles("Library", "/x/one.txt", "/x/two.txt")
	tt.Advance(time.Second)
	tap(tt, "two.txt")
	shot(tt, "import-small")
	tap(tt, "Import and apply")
	f.expect(t, "check /x/one.txt + /x/two.txt", "import /x/one.txt + /x/two.txt (left: two.txt) as Desk", "apply new")
}

// Files that were given and not used, and names that look the same.
func TestUnusedFilesAndLookAlikes(t *testing.T) {
	f := &fake{list: profiles("a"), preview: client.Preview{Name: "Desk", Kind: importer.WAV, Sides: []string{"a\x01.wav", "a.wav"}, Ask: true, Unused: []string{"eq.txt: all its filters are switched off"}}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x")
	tt.Advance(time.Second)
	sees(t, tt, "1 file is not used:", "eq.txt: all its filters are switched off")
	shot(tt, "import-unused")
	tap(tt, "a.wav (2)")
	sees(t, tt, "Left: a.wav (2)", "Right: a.wav (1)")
	tap(tt, "Import only")
	f.expect(t, "check /x", "import /x (left: a.wav) as Desk")
	// A new version of an export has no question, but this is worth a look.
	f.preview = client.Preview{Name: "Desk", Facts: []string{"Left: r FL.wav"}, Unused: []string{"eq.txt: r.yml goes first"}}
	tap(tt, "More", "Replace with a new version...")
	tt.FileDialog().Choose("/y/r.yml", "/y/eq.txt")
	tt.Advance(time.Second)
	sees(t, tt, "eq.txt: r.yml goes first")
	tap(tt, "Replace")
	f.expect(t, "check /y/r.yml + /y/eq.txt", "reimport a /y/r.yml + /y/eq.txt")
}

// The dialog names the files that were read for each side.
func TestTextFileWithIncludes(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "Desk", Kind: importer.Text, Facts: []string{"Left: 19 filters, volume -6 dB, with left.txt", "Right: 13 filters, volume -6 dB, with right.txt", "Works at every sample rate"}}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x/Desk.txt")
	tt.Advance(time.Second)
	sees(t, tt, "with left.txt", "with right.txt")
	shot(tt, "import-include")
}

// A new version can need the same answer.
func TestReplaceAsksForTheSidesToo(t *testing.T) {
	f := &fake{list: profiles("a"), preview: client.Preview{Name: "Desk", Kind: importer.WAV, Sides: []string{"one.wav", "two.wav"}, Ask: true}}
	tt := start(t, f)
	tap(tt, "More", "Replace with a new version...")
	if !tt.FileDialog().Options().Multiple {
		t.Error("only one file can be chosen")
	}
	tt.FileDialog().Choose("/y/one.wav", "/y/two.wav")
	tt.Advance(time.Second)
	sees(t, tt, "Replace Profile a?")
	tap(tt, "one.wav", "Replace")
	f.expect(t, "check /y/one.wav + /y/two.wav", "reimport a /y/one.wav + /y/two.wav (left: one.wav)")
}

func TestOneFilterForBothSides(t *testing.T) {
	f := &fake{preview: client.Preview{Name: "HD 600", Kind: importer.WAV, Sides: []string{"HD 600.wav"}, AskBoth: true}}
	tt := start(t, f)
	tt.DropFiles("Library", "/x/HD 600.wav")
	tt.Advance(time.Second)
	sees(t, tt, "This is one filter")
	shot(tt, "import-both")
	if !off(tt, "Import only") || !off(tt, "Import and apply") {
		t.Error("imports without an answer")
	}
	tap(tt, "Use it for both sides", "Import and apply")
	f.expect(t, "check /x/HD 600.wav", "import /x/HD 600.wav (both) as HD 600", "apply new")
}
