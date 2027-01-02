package system

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"easycamilla/internal/fakeaudio"
)

func TestMain(m *testing.M) { fakeaudio.Main(m) }

type audio struct {
	fakeaudio.Audio
	t *testing.T
}

func newAudio(t *testing.T) audio { return audio{fakeaudio.New(t), t} }

func (a audio) ok(err error) {
	a.t.Helper()
	if err != nil {
		a.t.Fatal(err)
	}
}

// route starts the filters, without an engine.
func (a audio) route(output string, auto bool) *Route {
	a.t.Helper()
	r, err := Prepare(output, 48000, false)
	a.ok(err)
	a.ok(r.Activate(auto))
	a.t.Cleanup(func() { active.Store(false); r.lock.Close() })
	return r
}

// pactl 16 warns on stderr about a name such as "Anna’s AirPods".
func TestWarningsOfPactlAreNotPartOfTheList(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	a.Change(func(f *fakeaudio.State) { f.Noise = "Invalid non-ASCII character: 0xffffffe2\n" })
	if all, err := sinks(); err != nil || len(all) != 1 {
		t.Errorf("got %v, %v", all, err)
	}
	// It also gives "(null)" for such a description.
	a.Change(func(f *fakeaudio.State) { f.Sinks["speaker"].Description = "(null)" })
	if list, err := Outputs(); err != nil || len(list) != 1 || list[0].Label != "speaker" {
		t.Errorf("got %+v, %v", list, err)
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
	a.Sink("speaker", 50, false)
	a.Sink("dac", 40, false)
	r := a.route("", false)
	a.Set(InputSink, 50, true) // the mute key
	a.ok(r.SyncVolume())
	a.move(r, "dac")
	a.Expect("muted, then another output", "dac 40% muted", InputSink+" 40% muted")
	a.Set(InputSink, 40, false)
	a.ok(r.SyncVolume())
	a.Expect("the user unmutes", "dac 40%")
}

func TestStartOnAnotherOutputIsNotLouder(t *testing.T) {
	for name, c := range map[string]struct {
		speaker, dac int
		muted        bool // the speaker, by the user
		want         string
	}{"louder": {20, 100, false, "dac 20%"}, "softer": {60, 30, false, "dac 30%"}, "muted": {20, 100, true, "dac 20% muted"}} {
		t.Run(name, func(t *testing.T) {
			a := newAudio(t)
			a.Sink("speaker", c.speaker, c.muted)
			a.Sink("dac", c.dac, false)
			a.route("dac", false)
			a.Expect("on dac", c.want, InputSink+c.want[3:])
			a.ExpectDefault("on dac", InputSink)
		})
	}
}

// 0.1.0 applied the volume twice, and saved no last volume. The first start
// after an upgrade must not be louder than what was heard: 50% of 50%.
func TestFirstAutomaticStartAfterVersion010(t *testing.T) {
	a := newAudio(t)
	a.Sink("dac", 50, false)
	r := a.route("dac", true)
	a.Expect("login after the upgrade", "dac 25%", InputSink+" 25%")
	_, err := r.Close(true, false)
	a.ok(err)
	a.route("dac", true)
	a.Expect("the next login", "dac 25%", InputSink+" 25%")
}

func TestFirstStartByTheUserKeepsTheVolume(t *testing.T) {
	a := newAudio(t)
	a.Sink("dac", 50, false)
	a.route("dac", false)
	a.Expect("turned on by the user", "dac 50%")
}

// The first attempt fails after the device was lowered. The next one must not
// lower it again.
func TestFirstAutomaticStartThatFailsLowersOnce(t *testing.T) {
	a := newAudio(t)
	a.Sink("dac", 50, false)
	r, err := Prepare("dac", 48000, false)
	a.ok(err)
	a.Change(func(f *fakeaudio.State) { f.Sinks[InputSink].Stuck = true })
	if r.Activate(true) == nil {
		t.Fatal("no error")
	}
	a.Expect("the attempt that failed", "dac 25%")
	_, err = r.Close(true, false)
	a.ok(err)
	a.route("dac", true)
	a.Expect("the next attempt", "dac 25%", InputSink+" 25%")
}

// At login, or after a restart of PipeWire, another output can be the default.
func TestAutomaticStartKeepsTheVolume(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 10, false)
	a.Sink("dac", 50, false)
	r := a.route("dac", true)
	a.Expect("first start, no volume is known: the lowest of both", "dac 10%")
	a.Set(InputSink, 50, false)
	a.ok(r.SyncVolume())
	a.Expect("the volume keys", "dac 50%")
	for range 2 {
		_, err := r.Close(true, false)
		a.ok(err)
		a.Expect("logout", "speaker 10% muted")
		r = a.route("dac", true)
		a.Expect("login", "dac 50%", InputSink+" 50%", "speaker 10%")
	}
	// The device comes back louder than it was with the filters.
	_, err := r.Close(true, false)
	a.ok(err)
	a.Set("dac", 90, false)
	r = a.route("dac", true)
	a.Expect("login, dac was reset to 90%", "dac 50%", InputSink+" 50%")
	// A mute of the user stays.
	a.Set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	_, err = r.Close(true, false)
	a.ok(err)
	r = a.route("dac", true)
	a.Expect("login, muted by the user", "dac 50% muted", InputSink+" 50% muted")
	// The user turns it on: now the speaker counts.
	a.Set(InputSink, 50, false)
	a.ok(r.SyncVolume())
	_, err = r.Close(false, false)
	a.ok(err)
	a.route("dac", false)
	a.Expect("turned on by the user", "dac 10%")
}

func TestOffGoesToTheChosenOutput(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 100, false)
	a.Sink("dac", 30, false)
	r := a.route("", false)
	a.Set(InputSink, 30, false)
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
	a.ExpectDefault("off", "dac")
	a.Expect("off", "dac 30%", InputSink+" gone")
	if muted != "" {
		t.Errorf("%s is muted", muted)
	}
}

// The filters play on the chosen output, and another one is the default.
func TestOffOnAnotherDevice(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 100, false)
	a.Sink("dac", 50, false)
	r := a.route("dac", false)
	// 50% is 60*log10(0.5) = -18 dB.
	if up, err := r.Louder(); err != nil || up < 17.9 || up > 18.2 {
		t.Errorf("%v dB louder, %v; want 18", up, err)
	}
	a.Set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	muted, err := r.Close(false, false)
	a.ok(err)
	a.ExpectDefault("off", "speaker")
	a.Expect("off while muted by the user", "speaker 100% muted", "dac 50% muted")
	if muted != "speaker" {
		t.Errorf("reported as muted: %q", muted)
	}
}

func TestDeviceThatReturnsIsNotLouder(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 30, false)
	r := a.route("", false)
	a.Change(func(f *fakeaudio.State) { f.Add("speaker", 100, false) }) // another index
	a.ok(r.SyncVolume())
	a.Expect("replugged within a second", "speaker 30%", InputSink+" 30%")
	a.Change(func(f *fakeaudio.State) { f.Add("speaker", 100, false) })
	a.ok(r.Returned())
	a.Expect("replugged", "speaker 30%", InputSink+" 30%")
	a.Change(func(f *fakeaudio.State) { f.Add("speaker", 20, true) })
	a.ok(r.Returned())
	a.Expect("replugged, softer and muted", "speaker 20% muted", InputSink+" 20% muted")
	r.since = time.Now().Add(-time.Minute)
	a.Set("speaker", 60, false) // in the sound settings
	a.ok(r.SyncVolume())
	a.Expect("changed on the device by the user", "speaker 60%", InputSink+" 60%")
}

func TestVolumeThatFailsIsTriedAgain(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	r := a.route("", false)
	stuck := func(on bool) { a.Change(func(f *fakeaudio.State) { f.Sinks["speaker"].Stuck = on }) }
	stuck(true)
	a.Set(InputSink, 10, true)
	for range 2 {
		if r.SyncVolume() == nil {
			t.Error("no error")
		}
		a.Expect("the device refuses", "speaker 50%", InputSink+" 10% muted")
	}
	stuck(false)
	a.ok(r.SyncVolume())
	a.Expect("the device accepts", "speaker 10% muted", InputSink+" 10% muted")
	// A device that only knows steps is no failure. Both show what it took.
	a.Change(func(f *fakeaudio.State) { f.Sinks["speaker"].Step = 65536 / 10 })
	a.Set(InputSink, 37, false)
	a.ok(r.SyncVolume())
	a.ok(r.SyncVolume())
	a.Expect("steps of 10%", "speaker 30%", InputSink+" 30%")
}

// The window or a command looks at the mute while the filters are off.
func TestLaterMuteOfTheUserStays(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	a.Sink("dac", 50, false)
	r := a.route("", false)
	_, err := r.Close(true, false)
	a.ok(err)
	a.ok(safeMute(r.Dir, "dac")) // a second one must not replace the first
	a.Expect("logout", "speaker 50% muted", "dac 50% muted")
	a.Set("speaker", 50, false)
	CheckMuted()
	a.Set("speaker", 50, true)
	a.route("speaker", false)
	a.Expect("muted again by the user, then turned on", "speaker 50% muted", "dac 50%")
}

func TestOutputWithMoreChannelsIsRefused(t *testing.T) {
	a := newAudio(t)
	a.Sink("surround", 50, false)
	a.Change(func(f *fakeaudio.State) {
		f.Sinks["surround"].Map = "front-left,front-right,rear-left,rear-right,front-center,lfe"
	})
	const want = "has 6 channels"
	if err := CheckOutput("surround", false); !contains(err, want) || !contains(err, "stereo profile") {
		t.Errorf("CheckOutput: %v", err)
	}
	if r, err := Prepare("", 48000, false); !contains(err, want) {
		t.Errorf("Prepare: %v", err)
		if r != nil {
			r.lock.Close()
		}
	}
	a.Expect("refused", "surround 50%", InputSink+" gone")
}

// PipeWire was restarted, and the devices come back one by one.
func TestGuardMutesEachDefaultOnce(t *testing.T) {
	a := newAudio(t)
	g := StartGuard()
	defer g.Stop()
	muted := func(name string) bool { m, err := Muted(name); return err == nil && m }
	a.Sink("speaker", 50, false)
	if !eventually(func() bool { return muted("speaker") }) {
		t.Fatal("the output that appeared is not muted")
	}
	a.Sink("dac", 50, false)
	a.Set("speaker", 50, false) // by the user
	time.Sleep(200 * time.Millisecond)
	a.Expect("unmuted by the user, and another device that is not the default", "speaker 50%", "dac 50%")
	a.Change(func(f *fakeaudio.State) { f.Default = "dac" })
	if !eventually(func() bool { return muted("dac") }) {
		t.Error("the next default output is not muted")
	}
	// The filters come back.
	dir, err := StateDir()
	a.ok(err)
	a.ok(os.WriteFile(filepath.Join(dir, lastFile), []byte(`{"output":"dac","volume":[32768,32768]}`), 0o600))
	a.route("dac", true)
	time.Sleep(200 * time.Millisecond)
	a.Expect("filters on", "speaker 50%", "dac 50%", InputSink+" 50%")
}

func TestSilenceIsExplained(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, true)
	if s, err := FindSilence(); err != nil || s != (Silence{}) {
		t.Errorf("muted by the user: %+v", s)
	}
	a.Set("speaker", 50, false)
	r := a.route("", false)
	if s, err := FindSilence(); err != nil || !s.Stuck {
		t.Errorf("players on the virtual sink: %+v", s)
	}
	_, err := r.Close(true, false)
	a.ok(err)
	if s, err := FindSilence(); err != nil || s.Stuck || s.Muted != "speaker" {
		t.Errorf("after logout: %+v", s)
	}
	a.Set("speaker", 50, false)
	if s, err := FindSilence(); err != nil || s != (Silence{}) {
		t.Errorf("unmuted: %+v", s)
	}
}

// The sound that the user hears at an automatic start counts, and only that.
func TestAutomaticStartWhileMusicPlays(t *testing.T) {
	plays := []fakeaudio.Stream{{Sink: "other"}}
	for name, c := range map[string]struct {
		streams []fakeaudio.Stream
		muted   bool // by the user
		guarded bool // muted by us
		want    string
	}{
		"music plays":                {plays, false, false, "dac 10%"},
		"music plays, muted by user": {plays, true, false, "dac 10% muted"},
		"music plays, muted by us":   {plays, false, true, "dac 50%"},
		"nothing plays":              {nil, false, false, "dac 50%"},
		"nothing plays, muted":       {nil, true, false, "dac 50%"},
		"paused":                     {[]fakeaudio.Stream{{Sink: "other", Corked: true}}, true, false, "dac 50%"},
		"our own silence":            {[]fakeaudio.Stream{{Sink: "other", App: "EasyCamilla"}}, true, false, "dac 50%"},
		"on a third device":          {[]fakeaudio.Stream{{Sink: "hdmi"}}, true, false, "dac 50%"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAudio(t)
			a.Sink("other", 10, false)
			a.Sink("hdmi", 5, true)
			a.Sink("dac", 50, false)
			r := a.route("dac", true)
			a.Set(InputSink, 50, false) // so the last volume is known
			a.ok(r.SyncVolume())
			_, err := r.Close(true, false)
			a.ok(err) // logout: "other" is muted by us
			if !c.guarded {
				a.Set("other", 10, false)
				CheckMuted()
				a.Set("other", 10, c.muted)
			}
			a.Change(func(f *fakeaudio.State) { f.Streams = c.streams })
			a.route("dac", true)
			a.Expect("login", c.want, InputSink+c.want[3:])
		})
	}
}

// An output that was chosen while the filters were off: the dialog promised
// that it does not get louder. The mute of a silent output says nothing.
func TestAutomaticStartOnAnOutputThatIsNew(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 20, false)
	a.Sink("dac", 100, false)
	r := a.route("speaker", false)
	_, err := r.Close(false, false)
	a.ok(err)
	a.Set("speaker", 20, true)
	r = a.route("dac", true)
	a.Expect("the last volume is that of another output", "dac 20%", InputSink+" 20%")
	a.Set(InputSink, 40, false)
	a.ok(r.SyncVolume())
	_, err = r.Close(true, false)
	a.ok(err)
	a.route("dac", true)
	a.Expect("from now on, its own", "dac 40%")
}

// The device comes back as its hardware says, and the guard mutes it.
func TestMuteOfTheUserSurvivesARestart(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	r := a.route("", false)
	a.Set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	a.Change(func(f *fakeaudio.State) {
		delete(f.Sinks, InputSink)
		f.Default = "speaker"
		f.Add("speaker", 100, false)
	})
	_, err := r.Close(true, true)
	a.ok(err)
	a.route("speaker", true)
	a.Expect("the filters are back", "speaker 50% muted", InputSink+" 50% muted")
	if names := mutedByUs(r.Dir); len(names) != 0 {
		t.Errorf("the mute counts as ours: %v", names)
	}
}

func TestOffLeavesAnotherOutputAlone(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 30, false)
	a.Sink("dac", 50, false)
	r := a.route("dac", true)
	a.Set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	a.Change(func(f *fakeaudio.State) { f.Default = "speaker" }) // chosen in the sound settings
	_, err := r.Close(false, false)
	a.ok(err)
	a.Expect("the user listens to the speaker", "speaker 30%")
}

func TestQuickReplugAtTheSameVolume(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 30, false)
	r := a.route("", false)
	a.Change(func(f *fakeaudio.State) { f.Add("speaker", 30, false) })
	a.ok(r.SyncVolume())
	a.Set("speaker", 100, false)
	a.ok(r.SyncVolume())
	a.Expect("the device itself, a moment after it returned", "speaker 30%", InputSink+" 30%")
	r.since = time.Now().Add(-time.Minute)
	a.Set("speaker", 60, false) // in the sound settings
	a.ok(r.SyncVolume())
	a.Expect("the user raises the device after a replug", "speaker 60%")
}

func TestQuietestKeepsTheBalance(t *testing.T) {
	for _, c := range []struct{ device, before, want []int }{
		{[]int{60000, 60000}, []int{50000, 20000}, []int{50000, 20000}},
		{[]int{10000, 60000}, []int{50000, 20000}, []int{10000, 20000}},
		{[]int{60000}, []int{50000, 20000}, []int{20000}},
	} {
		if got := quietest(level{volume: c.device}, level{volume: c.before}).volume; !slices.Equal(got, c.want) {
			t.Errorf("device %v, before %v: got %v, want %v", c.device, c.before, got, c.want)
		}
	}
}

// PipeWire is away for a while, and then back.
func TestGuardWaitsQuietlyAndIsThereAtOnce(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	a.Change(func(f *fakeaudio.State) { f.Away, f.Calls = true, 0 })
	g := StartGuard()
	defer g.Stop()
	time.Sleep(1500 * time.Millisecond)
	a.Change(func(f *fakeaudio.State) {
		if f.Calls > 20 {
			t.Errorf("%d commands in 1.5 s while PipeWire is away", f.Calls)
		}
		f.Away = false
	})
	a.ok(os.MkdirAll(filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "pulse"), 0o700))
	l, err := net.Listen("unix", filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "pulse", "native"))
	a.ok(err)
	defer l.Close()
	time.Sleep(250 * time.Millisecond)
	a.Expect("a quarter of a second after PipeWire is back", "speaker 50% muted")
}

// The guard saw the speaker as the default just before Activate released it.
func TestGuardLeavesPlayersOfTheFiltersAlone(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	a.route("", false)
	a.Change(func(f *fakeaudio.State) { f.Default = "speaker" }) // PipeWire can report the old one for a moment
	guardDefault(map[int]bool{})
	a.Expect("the filters are on", "speaker 50%")
}

// A device that we muted takes over while the user has muted the sound: from
// then on it is a mute of the user.
func TestChangeToAnOutputThatWeMuted(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	a.Sink("dac", 50, false)
	r := a.route("", false)
	a.ok(safeMute(r.Dir, "dac"))
	a.Set(InputSink, 50, true)
	a.ok(r.SyncVolume())
	a.move(r, "dac")
	a.Expect("changed", "dac 50% muted")
	if names := mutedByUs(r.Dir); len(names) != 0 {
		t.Errorf("counts as ours: %v", names)
	}
}

// The volume is on the device. If the virtual sink applies it too, the sound is
// softer than the questions assume, and off is louder than they say.
func TestVolumeThatCountsTwiceIsAFailure(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	a.Change(func(f *fakeaudio.State) { f.Twice = true })
	r, err := Prepare("", 48000, false)
	if !contains(err, "twice") {
		t.Errorf("got %v", err)
		if r != nil {
			r.lock.Close()
		}
	}
	a.Expect("refused", "speaker 50%", InputSink+" gone")
	a.ExpectDefault("refused", "speaker")
}

// PipeWire was restarted: players are on the normal output, without filters.
func TestLostFiltersMuteTheOutput(t *testing.T) {
	a := newAudio(t)
	a.Sink("speaker", 50, false)
	r := a.route("", false)
	a.Change(func(f *fakeaudio.State) {
		delete(f.Sinks, InputSink)
		f.Default = "speaker"
	})
	muted, err := r.Close(true, true)
	a.ok(err)
	a.Expect("lost", "speaker 50% muted")
	if names := mutedByUs(r.Dir); muted != "speaker" || len(names) != 1 {
		t.Errorf("reported %q, ours %v", muted, names)
	}
}

// What the check says about the chosen output, in words for people.
func TestDoctorNamesTheOutput(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("headphones", 50, false)
	a.Change(func(s *fakeaudio.State) {
		s.Rate = 48000
		s.Add("surround", 50, false).Map = "front-left,front-right,rear-left,rear-right"
		s.Add("effect", 50, false).Virtual = true
	})
	for name, want := range map[string]string{
		"alsa_output.pci.HiFi__Speaker__sink": "Chosen output: Speaker: not connected",
		"headphones":                          "",
		"":                                    "",
		"surround":                            "Output has two channels: surround has 4",
		"effect":                              "Output is a real device: effect",
	} {
		got := ""
		for _, f := range Doctor("/nonexistent", name) {
			if f.Output && !f.OK {
				got = f.What + ": " + f.Detail
			}
		}
		if got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
