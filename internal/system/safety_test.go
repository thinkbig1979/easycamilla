package system

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pactl 16 warns on stderr about a name such as "Anna’s AirPods".
func TestWarningsOfPactlAreNotPartOfTheList(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 50, false)
	a.change(func(f *fakeAudio) { f.Noise = "Invalid non-ASCII character: 0xffffffe2\n" })
	if all, err := sinks(); err != nil || len(all) != 1 {
		t.Errorf("got %v, %v", all, err)
	}
	// An error still says what pactl said, and a link that exists is fine.
	if _, err := Muted("gone"); err == nil || !contains(err, "No such entity") {
		t.Errorf("got %v", err)
	}
	if err := link("a", "b"); err != nil {
		t.Errorf("a link that exists already: %v", err)
	}
}

func contains(err error, text string) bool { return err != nil && strings.Contains(err.Error(), text) }

func (a audio) move(r *Route, to string) {
	a.t.Helper()
	now, err := r.Level()
	a.ok(err)
	a.ok(r.SetOutput(to, now))
}

func TestChangeOfOutputKeepsAMute(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 50, false)
	a.sink("dac", 40, false)
	r := a.route("", false)
	a.set(InputSink, 50, true) // the mute key
	a.ok(r.SyncVolume())
	a.move(r, "dac")
	a.expect("muted, then another output", "dac 40% muted", InputSink+" 40% muted")
	a.set(InputSink, 40, false)
	a.ok(r.SyncVolume())
	a.expect("the user unmutes", "dac 40%")
}

func TestStartOnAnotherOutputIsNotLouder(t *testing.T) {
	for name, c := range map[string]struct {
		speaker, dac int
		muted        bool // the speaker, by the user
		want         string
	}{"louder": {20, 100, false, "dac 20%"}, "softer": {60, 30, false, "dac 30%"}, "muted": {20, 100, true, "dac 20% muted"}} {
		t.Run(name, func(t *testing.T) {
			a := newAudio(t)
			a.sink("speaker", c.speaker, c.muted)
			a.sink("dac", c.dac, false)
			a.route("dac", false)
			a.expect("on dac", c.want, InputSink+c.want[3:])
			a.expectDefault("on dac", InputSink)
		})
	}
}

// At login, or after a restart of PipeWire, another output can be the default.
func TestAutomaticStartKeepsTheVolume(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 10, false)
	a.sink("dac", 50, false)
	r := a.route("dac", true)
	a.expect("first start, no volume is known", "dac 50%")
	for range 2 {
		_, err := r.Close(true, false)
		a.ok(err)
		a.expect("logout", "speaker 10% muted")
		r = a.route("dac", true)
		a.expect("login", "dac 50%", InputSink+" 50%", "speaker 10%")
	}
	// The device comes back louder than it was with the filters.
	_, err := r.Close(true, false)
	a.ok(err)
	a.set("dac", 90, false)
	r = a.route("dac", true)
	a.expect("login, dac was reset to 90%", "dac 50%", InputSink+" 50%")
	// A mute of the user stays.
	a.set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	_, err = r.Close(true, false)
	a.ok(err)
	r = a.route("dac", true)
	a.expect("login, muted by the user", "dac 50% muted", InputSink+" 50% muted")
	// The user turns it on: now the speaker counts.
	a.set(InputSink, 50, false)
	a.ok(r.SyncVolume())
	_, err = r.Close(false, false)
	a.ok(err)
	a.route("dac", false)
	a.expect("turned on by the user", "dac 10%")
}

func TestOffGoesToTheChosenOutput(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 100, false)
	a.sink("dac", 30, false)
	r := a.route("", false)
	a.set(InputSink, 30, false)
	a.ok(r.SyncVolume())
	a.move(r, "dac")
	if up, err := r.Louder(); err != nil || up != 0 {
		t.Errorf("same device: %v dB louder, %v", up, err)
	}
	// As after a crash: only the file is left.
	var saved Route
	b, err := os.ReadFile(filepath.Join(r.Dir, "route.json"))
	a.ok(err)
	a.ok(json.Unmarshal(b, &saved))
	if saved.Previous != "dac" || saved.Output != "dac" {
		t.Errorf("saved: %s", b)
	}
	muted, err := r.Close(false, false)
	a.ok(err)
	a.expectDefault("off", "dac")
	a.expect("off", "dac 30%", InputSink+" gone")
	if muted != "" {
		t.Errorf("%s is muted", muted)
	}
}

// The filters play on the chosen output, and another one is the default.
func TestOffOnAnotherDevice(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 100, false)
	a.sink("dac", 50, false)
	r := a.route("dac", true)
	// 50% is 60*log10(0.5) = -18 dB.
	if up, err := r.Louder(); err != nil || up < 17.9 || up > 18.2 {
		t.Errorf("%v dB louder, %v; want 18", up, err)
	}
	a.set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	muted, err := r.Close(false, false)
	a.ok(err)
	a.expectDefault("off", "speaker")
	a.expect("off while muted by the user", "speaker 100% muted", "dac 50% muted")
	if muted != "speaker" {
		t.Errorf("reported as muted: %q", muted)
	}
}

func TestDeviceThatReturnsIsNotLouder(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 30, false)
	r := a.route("", false)
	a.change(func(f *fakeAudio) { f.add("speaker", 100, false) }) // another index
	a.ok(r.SyncVolume())
	a.expect("replugged within a second", "speaker 30%", InputSink+" 30%")
	a.change(func(f *fakeAudio) { f.add("speaker", 100, false) })
	a.ok(r.Returned())
	a.expect("replugged", "speaker 30%", InputSink+" 30%")
	a.change(func(f *fakeAudio) { f.add("speaker", 20, true) })
	a.ok(r.Returned())
	a.expect("replugged, softer and muted", "speaker 20% muted", InputSink+" 20% muted")
	a.set("speaker", 60, false) // in the sound settings
	a.ok(r.SyncVolume())
	a.expect("changed on the device by the user", "speaker 60%", InputSink+" 60%")
}

func TestVolumeThatFailsIsTriedAgain(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 50, false)
	r := a.route("", false)
	stuck := func(on bool) { a.change(func(f *fakeAudio) { f.Sinks["speaker"].Stuck = on }) }
	stuck(true)
	a.set(InputSink, 10, true)
	for range 2 {
		if r.SyncVolume() == nil {
			t.Error("no error")
		}
		a.expect("the device refuses", "speaker 50%", InputSink+" 10% muted")
	}
	stuck(false)
	a.ok(r.SyncVolume())
	a.expect("the device accepts", "speaker 10% muted", InputSink+" 10% muted")
	// A device that only knows steps is no failure. Both show what it took.
	a.change(func(f *fakeAudio) { f.Sinks["speaker"].Step = 65536 / 10 })
	a.set(InputSink, 37, false)
	a.ok(r.SyncVolume())
	a.ok(r.SyncVolume())
	a.expect("steps of 10%", "speaker 30%", InputSink+" 30%")
}
