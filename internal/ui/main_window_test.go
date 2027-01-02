package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bankai-tensei/gowaku"
	"github.com/bankai-tensei/gowaku/gowakutest"
	"github.com/bankai-tensei/gowaku/input"

	"easycamilla/internal/daemon"
	"easycamilla/internal/engine"
	"easycamilla/internal/importer"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
)

func sample(path engine.Path) State {
	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.Local)
	return State{Now: now,
		Outputs: []system.Output{{Name: "alsa_output.pci-0000_00_1f.3-platform-skl_hda_dsp_generic.HiFi__Speaker__sink", Label: "Speaker", Hardware: true, Stereo: true}},
		Status: daemon.Status{Status: session.Status{State: session.Running, Path: path, InUse: true, Output: "alsa_output.pci-0000_00_1f.3-platform-skl_hda_dsp_generic.HiFi__Speaker__sink"},
			Profile: &daemon.Ref{ID: "laptop-desk", Version: 1}, Name: "Laptop desk", BypassGain: -10.2, Louder: 10.2},
		Library: []library.Entry{
			{ID: "laptop-desk", Name: "Laptop desk", Current: 1, Versions: []library.Version{{Number: 1, Rate: 48000, Channels: 2, Imported: now.Add(-3*time.Hour - 43*time.Minute)}}},
			{ID: "example", Name: "Example: second profile", Current: 2, Versions: []library.Version{{Number: 1}, {Number: 2, Rate: 48000, Channels: 2, Imported: now.AddDate(0, 0, -3)}}},
		}}
}

// actions records what the window asks for.
func actions(got *[]string) Actions {
	add := func(s string) { *got = append(*got, s) }
	return Actions{
		Switch: func(p engine.Path) { add("switch:" + string(p)) }, Match: func(bool) { add("match") }, Apply: func(id string) { add("apply:" + id) },
		Restore: func() { add("restore") }, More: func(gowaku.BuildContext, string) { add("more") }, Start: func() { add("start") }, Setup: func() { add("setup") }, Output: func() { add("output") }, Import: func([]string) { add("import") }, Off: func() { add("off") }, Undo: func() { add("undo") }, Close: func() { add("close") },
	}
}

func shot(tt *gowakutest.Tester, name string) {
	if dir := os.Getenv("SCREENSHOTS"); dir != "" {
		tt.SaveScreenshot(filepath.Join(dir, name+".png"))
	}
}

func TestEverySituationSaysWhatToDo(t *testing.T) {
	change := func(f func(*State)) State { s := sample(engine.Filtered); f(&s); return s }
	for name, c := range map[string]struct {
		s    State
		dark bool
		want []string // must be on screen
		not  string
	}{
		"on":            {sample(engine.Filtered), false, []string{"Space", "Ctrl+O", "Close, filters stay on", "All keys (F1)", "Turn off"}, ""},
		"bypassed-dark": {sample(engine.Bypassed), true, []string{"Space"}, ""},
		"first-start":   {State{Loaded: true}, false, []string{"Drop your correction here", "Files from Cavern QuickEQ, Room EQ Wizard, AutoEq and similar programs.", "Close"}, "Space"},
		"muted":         {change(func(s *State) { s.Outputs[0].Muted = true }), false, []string{"Speaker is muted"}, ""},
		"not-in-use":    {change(func(s *State) { s.Status.InUse = false }), false, []string{"You are not hearing the filters"}, ""},
		"unplugged":     {change(func(s *State) { s.Status.State = session.Waiting; s.Status.Path = "" }), false, []string{"Speaker is not connected", "Turn off"}, "Space"},
		"silent-muted": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped}, Last: &daemon.Ref{ID: "laptop-desk", Version: 1}, Fix: "start",
				Silent: "Speaker is muted for safety, because sound without the filters can be much louder. Turn the filters on again, or turn the volume down and unmute it in the sound settings."}
		}), false, []string{"The sound is muted", "Speaker is muted for safety", "Turn on"}, "Space"},
		"silent-killed": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped}, Last: &daemon.Ref{ID: "laptop-desk", Version: 1}, Fix: "restore",
				Silent: "The background process was stopped. Turn the filters on again, or restore the normal sound: it comes back muted, because it can be much louder."}
		}), false, []string{"There is no sound", "Restore"}, "Space"},
		"waiting-elsewhere": {change(func(s *State) {
			s.Status.State, s.Status.Path, s.Status.Meanwhile = session.Waiting, "", "Until then, sound plays on HDMI, without the filters."
		}), false, []string{"Waiting, no filters", "You are not hearing the filters", "sound plays on HDMI", "Turn off"}, "Space"},
		"open-port":      {change(func(s *State) { s.Status.Open = "pidfd_getfd: operation not permitted" }), false, []string{"CamillaDSP is open to other programs", "write files in your name", "Details"}, ""},
		"held":           {change(func(s *State) { s.Status.Held = 17 }), false, []string{"Softer than usual", "kept 17 dB softer. The filters came on by themselves, and would be louder than the last time.", "Normal level"}, ""},
		"volume-refused": {change(func(s *State) { s.Status.VolumeProblem = "the mute of speaker could not be changed" }), false, []string{"Speaker does not take your volume or mute", "The sound may still play"}, ""},
		"old-version": {change(func(s *State) {
			s.Library[0].Current, s.Library[0].Versions = 2, []library.Version{{Number: 1, Rate: 48000, Channels: 2}, {Number: 2, Rate: 48000, Channels: 2}}
		}), false, []string{"version 1 of 2"}, ""},
		"converted": {change(func(s *State) {
			s.Library[1].Versions[1] = library.Version{Number: 2, Kind: importer.WAV, Rate: 44100, Channels: 2, Imported: s.Now.AddDate(0, 0, -3), Rates: map[int]string{48000: "x", 96000: "x"}}
		}), false, []string{"FIR, 44.1 kHz, converted to 48 and 96 kHz, imported 29 Dec 2026, version 2 of 2"}, ""},
		"chosen-output-gone": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped, Output: s.Status.Output, Problem: "the output is not connected"}, Last: s.Status.Profile}
			s.Outputs = []system.Output{{Name: "a__Headphones__sink", Label: "Headphones", Hardware: true, Stereo: true}}
			s.Findings = []system.Finding{{What: "Chosen output: Speaker", Output: true}}
		}), true, []string{"Speaker is not connected", "Connect it, or choose another output.", "Choose"}, "needs something first"},
		// It was chosen in another mode, and the check is from before the user chose.
		"chosen-output-back": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped, Output: s.Status.Output}, Last: s.Status.Profile}
			s.Findings = []system.Finding{{What: "Chosen output: Speaker", Output: true}}
		}), false, []string{"Turn on"}, "not connected"},
		"chosen-output-unfit": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped, Output: s.Status.Output}, Last: s.Status.Profile}
			s.Outputs[0].Stereo, s.Outputs[0].Channels = false, 6
		}), false, []string{"The filters cannot play on Speaker", "It needs a stereo profile in the sound settings. Or choose another output.", "Choose"}, "needs something first"},
		"missing": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped}}
			s.Findings = []system.Finding{{What: "Command pactl", OK: true}, {What: "PipeWire is the sound system"}}
		}), false, []string{"This computer needs something first", "This check failed: PipeWire is the sound system.", "Show me"}, "Not found"},
		"stopped": {change(func(s *State) {
			s.Status = daemon.Status{Status: session.Status{State: session.Stopped, Problem: "CamillaDSP stopped"}}
		}), true, []string{"The filters have stopped"}, "Space"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			tt := gowakutest.New(t, Main{State: c.s, Actions: actions(&got)}, gowakutest.Options{Width: 680, Height: 600, Scale: 2, Dark: c.dark})
			tt.Advance(time.Second)
			shot(tt, name)
			for _, w := range tt.Warnings() {
				t.Error(w)
			}
			screen := tt.Dump()
			for _, s := range c.want {
				if !strings.Contains(screen, s) {
					t.Errorf("%q is not on screen:\n%s", s, screen)
				}
			}
			if name == "converted" {
				if n, ok := tt.Find(c.want[0]); !ok || n.Rect.H > 24 {
					t.Errorf("the line wraps: %+v", n)
				}
			}
			if c.not != "" && strings.Contains(screen, c.not) {
				t.Errorf("%q is on screen, but does not work now", c.not)
			}
		})
	}
}

func TestKeys(t *testing.T) {
	s := sample(engine.Filtered)
	s.Status.Previous = &daemon.Ref{ID: "example", Version: 2}
	var got []string
	tt := gowakutest.New(t, Main{State: s, Actions: actions(&got)}, gowakutest.Options{Width: 680, Height: 600, Scale: 2})
	for _, c := range []struct {
		key  input.KeyCode
		mods input.Modifiers
		want string
	}{
		{input.KeySpace, 0, "switch:"}, {input.KeyF, 0, "switch:FILTERS ON"}, {input.KeyB, 0, "switch:BYPASSED"}, {input.KeyZ, input.ModControl, "undo"},
		{input.KeyO, input.ModControl, "import"}, {input.KeyP, input.ModControl, "output"}, {input.KeyT, input.ModControl, "off"}, {input.KeyQ, input.ModControl, "close"},
	} {
		got = nil
		if tt.Key(c.key, c.mods); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: got %q", c.want, got)
		}
	}
	// A click leaves the focus on a button. Space must still switch, not repeat the click.
	for _, button := range []string{"Apply", "Bypassed", "Import...", "Match loudness  (bypass -10.2 dB)", "Turn off"} {
		tt.Tap(button)
		got = nil
		if tt.Key(input.KeySpace, 0); len(got) != 1 || got[0] != "switch:" {
			t.Errorf("Space after a click on %s: %q", button, got)
		}
	}
	tt.Key(input.KeyF1, 0)
	shot(tt, "help")
	if _, ok := tt.Find("Turn the filters off"); !ok {
		t.Error("F1 does not show the help")
	}
}
