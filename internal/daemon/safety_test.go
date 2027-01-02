package daemon

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"easycamilla/internal/fakeaudio"
	"easycamilla/internal/importer"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
)

func TestMain(m *testing.M) { fakeaudio.Main(m) }

// export writes a Cavern export of one tap per channel, so a plain gain.
func export(t *testing.T, gain float32) string {
	t.Helper()
	dir := t.TempDir()
	var b bytes.Buffer
	b.WriteString("RIFF\x28\x00\x00\x00WAVEfmt ")
	for _, x := range []any{uint32(16), uint16(3), uint16(1), uint32(48000), uint32(48000 * 4), uint16(4), uint16(32)} {
		_ = binary.Write(&b, binary.LittleEndian, x)
	}
	b.WriteString("data\x04\x00\x00\x00")
	_ = binary.Write(&b, binary.LittleEndian, gain)
	yml := "filters:\n"
	for _, c := range []string{"FL", "FR"} {
		yml += "  " + c + ":\n    type: Conv\n    parameters: {type: Wav, filename: " + c + ".wav}\n"
		if err := os.WriteFile(filepath.Join(dir, c+".wav"), b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	yml += "pipeline:\n  - {type: Filter, channel: 0, names: [FL]}\n  - {type: Filter, channel: 1, names: [FR]}\n"
	if err := os.WriteFile(filepath.Join(dir, "x.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// newDaemon has the profiles soft (-20 dB) and medium (-6 dB), and no engine.
func newDaemon(t *testing.T) *daemon {
	t.Helper()
	dir := t.TempDir()
	d := &daemon{dirs: Dirs{State: filepath.Join(os.Getenv("XDG_STATE_HOME"), "easycamilla"), Config: dir, Data: dir}}
	d.settings = Settings{RampMs: 40, BufferMs: 80, Output: "speaker", Engine: "/nonexistent/camilladsp"}
	var err error
	if err = os.MkdirAll(d.dirs.State, 0o755); err != nil {
		t.Fatal(err)
	}
	if d.lib, err = library.Open(d.dirs.Profiles()); err != nil {
		t.Fatal(err)
	}
	for name, gain := range map[string]float32{"soft": .1, "medium": .5} {
		if _, err := d.lib.Import(importer.Source{Paths: []string{export(t, gain)}}, name); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// apply loads and uses a profile at once.
func (d *daemon) apply(ref Ref, confirmed *Louder, auto bool) (Response, error) {
	next, err := load(d.lib, ref, d.rate())
	if err != nil {
		return Response{}, err
	}
	return d.use(next, confirmed, auto)
}

func (d *daemon) startOnce() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.start()
}

func TestTurningMatchingOffAsksWhileTheFiltersAreOff(t *testing.T) {
	fakeaudio.New(t)
	d := newDaemon(t)
	d.saved.Active = &Ref{"medium", 1}
	off := true
	r, err := d.set(Request{NoMatch: &off})
	if err != nil || !strings.Contains(r.Confirm, "6.0 dB louder") || d.settings.NoMatch {
		t.Fatalf("no question: %+v, %v", r, err)
	}
	if r, err = d.set(Request{NoMatch: &off, Confirmed: &r.Louder}); err != nil || r.Confirm != "" || !d.settings.NoMatch {
		t.Fatalf("confirmed: %+v, %v", r, err)
	}
	// The same profile is fine now. One with a larger jump asks again.
	if r, _ = d.apply(Ref{"medium", 1}, nil, false); r.Confirm != "" {
		t.Errorf("asks for a jump that is confirmed: %s", r.Confirm)
	}
	r, _ = d.apply(Ref{"soft", 1}, nil, false)
	if !strings.Contains(r.Confirm, "20.0 dB louder") {
		t.Errorf("a larger jump: %+v", r)
	}
	if r, _ = d.apply(Ref{"soft", 1}, &r.Louder, false); r.Confirm != "" {
		t.Errorf("confirmed, and asks again: %s", r.Confirm)
	}
	// After login there is nobody to ask: matching is on again.
	if _, _ = d.apply(Ref{"soft", 1}, nil, true); d.settings.NoMatch {
		t.Error("an automatic start uses a jump that nobody confirmed")
	}
}

func TestRaisingTheBypassLevelAsks(t *testing.T) {
	fakeaudio.New(t)
	d := newDaemon(t)
	d.saved.Active, d.settings.Offset = &Ref{"medium", 1}, -3
	zero := 0.0
	if r, err := d.set(Request{Offset: &zero}); err != nil || !strings.Contains(r.Confirm, "3.0 dB louder") {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestConfirmationIsForOneFigure(t *testing.T) {
	need := Louder{Sound: 36}
	for name, c := range map[string]struct {
		confirmed *Louder
		asks      bool
	}{"none": {nil, true}, "10 dB": {&Louder{Sound: 10}, true}, "35.5 dB": {&Louder{Sound: 35.5}, false}, "another question": {&Louder{Bypass: 40}, true}} {
		if r := need.ask("x", c.confirmed); (r.Confirm != "") != c.asks || c.asks && r.Louder != need {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if r := (Louder{}).ask("x", nil); r.Confirm != "" {
		t.Error("asks for nothing")
	}
}

func TestOffCountsTheDevice(t *testing.T) {
	for name, c := range map[string]struct {
		filters, device float64
		want            string
	}{"filters": {10, 0, "Without the filters, sound will be about 10 dB louder."},
		"both":               {10, 31, "The sound goes back to another output, without the filters. It will be about 41 dB louder."},
		"device only":        {0.2, 18, "about 18 dB louder"},
		"softer device":      {10, -18, ""},
		"almost the same":    {0.5, 0, ""},
		"softer, but louder": {10, -5, "about 5 dB louder"}} {
		if r := askOff(c.filters, c.device, nil); !strings.Contains(r.Confirm, c.want) || (c.want == "") != (r.Confirm == "") {
			t.Errorf("%s: %q", name, r.Confirm)
		}
	}
}

// After login, while the output is not connected.
func TestWaitingForTheOutput(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("other", 50, false)
	d := newDaemon(t)
	d.saved.Active, d.starting = &Ref{"soft", 1}, time.Now().Add(-time.Hour)
	// No profile is read as long as there is no output: it costs 5% of a core.
	if err := os.Rename(d.dirs.Profiles()+"/soft/v1", d.dirs.Profiles()+"/soft/away"); err != nil {
		t.Fatal(err)
	}
	d.startOnce()
	s := d.status()
	if s.State != session.Waiting || !strings.Contains(s.Problem, "not connected") {
		t.Errorf("%+v", s)
	}
	if s.Profile == nil || s.Profile.ID != "soft" || s.Name != "soft" {
		t.Errorf("the profile that waits is not reported: %+v %q", s.Profile, s.Name)
	}
}

// The user turns the filters on, and the chosen output is gone. The answer
// offers the one that players use now. Laptops do this: with something in the
// headphone jack, the speaker no longer exists.
func TestChosenOutputIsGone(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("headphones", 50, false)
	a.Change(func(s *fakeaudio.State) { s.Rate = 48000 })
	d := newDaemon(t)
	d.settings.Output = "alsa_output.pci.HiFi__Speaker__sink"
	d.saved.Active = &Ref{"soft", 1}
	ask := func(q Request) (Response, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.handle(q)
	}
	for _, q := range []Request{{Op: "start"}, {Op: "apply", Profile: Ref{"medium", 1}}} {
		r, err := ask(q)
		if err == nil || err.Error() != "Speaker is not connected. Connect it, or choose another output" {
			t.Errorf("%s: %v", q.Op, err)
		}
		if r.Instead != "headphones" || r.Offer != "Speaker is not connected. Your sound now goes to headphones. Use the filters there?" {
			t.Errorf("%s: %+v", q.Op, r)
		}
	}
	a.ExpectDefault("nothing was moved", "headphones")
	// An output that cannot be used is not offered.
	for name, change := range map[string]func(*fakeaudio.Sink){
		"surround":  func(s *fakeaudio.Sink) { s.Map = "front-left,front-right,rear-left,rear-right" },
		"an effect": func(s *fakeaudio.Sink) { s.Virtual = true },
	} {
		var before fakeaudio.Sink
		a.Change(func(s *fakeaudio.State) { before = *s.Sinks["headphones"]; change(s.Sinks["headphones"]) })
		if r, err := ask(Request{Op: "start"}); err == nil || r.Instead != "" || r.Offer != "" {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
		a.Change(func(s *fakeaudio.State) { *s.Sinks["headphones"] = before })
	}
	// After a yes, the client chooses it and starts again.
	now := "headphones"
	if _, err := ask(Request{Op: "set", Output: &now}); err != nil {
		t.Fatal(err)
	}
	r, err := ask(Request{Op: "start"})
	if err == nil || r.Instead != "" || strings.Count(err.Error(), "/nonexistent/camilladsp") != 1 {
		t.Errorf("there is no engine, said once: %+v, %v", r, err)
	}
}

func TestSilenceWhileOffIsReported(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, true)
	d := newDaemon(t)
	check := func(when, text, fix string) {
		t.Helper()
		for name, s := range map[string]Status{"no daemon": OfflineStatus(d.dirs), "idle daemon": d.status()} {
			if !strings.Contains(s.Silent, text) || (text == "") != (s.Silent == "") || s.Fix != fix {
				t.Errorf("%s, %s: %q, %q", when, name, s.Silent, s.Fix)
			}
		}
	}
	check("muted by the user", "", "")
	if err := os.WriteFile(filepath.Join(d.dirs.State, "muted-output"), []byte("speaker"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("muted by us", "speaker is muted for safety", "start")
	a.Set("speaker", 50, false)
	check("unmuted by the user", "", "")
	a.Set("speaker", 50, true)
	check("muted again by the user", "", "")
	a.Sink("easycamilla_input", 50, false)
	a.Change(func(f *fakeaudio.State) { f.Default = "easycamilla_input" })
	check("killed", "background process was stopped", "restore")
}

// PipeWire is away for a long time: keep trying, and keep the guard.
func TestStartGoesOnUntilTheSoundSystemIsBack(t *testing.T) {
	a := fakeaudio.New(t)
	d := newDaemon(t)
	d.saved.Active, d.starting, d.guard = &Ref{"soft", 1}, time.Now().Add(-time.Hour), system.StartGuard()
	defer d.settled()
	a.Change(func(f *fakeaudio.State) { f.Away = true })
	d.startOnce()
	if d.starting.IsZero() || d.guard == nil || !strings.Contains(d.status().Problem, "PipeWire") {
		t.Fatalf("gave up: %+v", d.status())
	}
	// It is back, but the start fails for another reason.
	a.Change(func(f *fakeaudio.State) { f.Away = false })
	a.Sink("speaker", 50, false)
	d.starting = time.Now().Add(-time.Minute)
	if err := os.RemoveAll(d.dirs.Profiles() + "/soft"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the guard
	d.startOnce()
	if !d.starting.IsZero() || d.guard != nil || d.status().Problem == "" {
		t.Errorf("tries without end: %+v", d.status())
	}
	a.Expect("gave up", "speaker 50% muted")
}

func TestWaitingSaysWhereTheSoundGoes(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("other", 50, false)
	d := newDaemon(t)
	d.saved.Active, d.starting = &Ref{"soft", 1}, time.Now()
	for _, c := range []struct {
		muted, byUs bool
		want        string
	}{{false, false, "sound plays on other, without the filters"}, {true, false, "other is muted"}, {true, true, "other is muted for safety"}} {
		a.Set("other", 50, c.muted)
		if c.byUs {
			if err := os.WriteFile(filepath.Join(d.dirs.State, "muted-output"), []byte("other"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if s := d.status(); !strings.Contains(s.Meanwhile, c.want) {
			t.Errorf("muted %v, by us %v: %q", c.muted, c.byUs, s.Meanwhile)
		}
	}
}

// A window of another version may look, and switch, but not more.
func TestOtherVersionsAreTold(t *testing.T) {
	fakeaudio.New(t)
	d := newDaemon(t)
	for body, want := range map[string]string{`{"op":"status"}`: "", `{"op":"off","louder":true}`: "another version", `{"op":"off","version":2}`: ""} {
		ours, theirs := net.Pipe()
		go d.serve(theirs)
		_, _ = ours.Write([]byte(body + "\n"))
		var r Response
		if err := json.NewDecoder(ours).Decode(&r); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(r.Error, want) || (want == "") != (r.Error == "") || r.Version != Protocol {
			t.Errorf("%s: %+v", body, r)
		}
	}
}

// Looking costs no commands while the filters run.
func TestStatusWhileRunningAsksNothing(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, false)
	a.Change(func(f *fakeaudio.State) { f.Calls = 0 })
	Status{Status: session.Status{State: session.Running}}.explained()
	a.Change(func(f *fakeaudio.State) {
		if f.Calls != 0 {
			t.Errorf("%d commands", f.Calls)
		}
	})
}

func TestOffIsMutedWithoutAnAnswer(t *testing.T) {
	question := Response{Confirm: "x", Louder: Louder{Sound: 10}}
	for name, c := range map[string]struct {
		question Response
		unknown  error
		quiet    bool
		asks     bool
		loud     bool
	}{
		"louder":              {question, nil, false, true, true},
		"not louder":          {Response{}, nil, false, false, true},
		"removal, louder":     {question, nil, true, false, false},
		"removal, not louder": {Response{}, nil, true, false, true},
		"figure not known":    {Response{}, os.ErrDeadlineExceeded, false, false, false},
	} {
		if r, loud := mayBeLoud(c.question, c.unknown, c.quiet); loud != c.loud || (r.Confirm != "") != c.asks {
			t.Errorf("%s: %v, %+v", name, loud, r)
		}
	}
}

func TestGuardEndsWithTheAttempts(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, true)
	d := newDaemon(t)
	d.starting, d.guard = time.Now(), system.StartGuard()
	time.Sleep(100 * time.Millisecond)
	d.settled()
	a.Sink("dac", 50, false)
	a.Change(func(f *fakeaudio.State) { f.Default = "dac" })
	time.Sleep(300 * time.Millisecond)
	a.Expect("the user decided", "dac 50%")
}

// request sends one request to the daemon, as a window does.
func request(t *testing.T, d *daemon, q Request) <-chan Response {
	t.Helper()
	q.Version = Protocol
	ours, theirs := net.Pipe()
	answer := make(chan Response, 1)
	go d.serve(theirs)
	go func() {
		_ = json.NewEncoder(ours).Encode(q)
		var r Response
		_ = json.NewDecoder(ours).Decode(&r)
		answer <- r
	}()
	return answer
}

// slowProfile is a daemon whose profile eq needs filters for a new sample rate.
// Another process has the library, so making them waits until release.
func slowProfile(t *testing.T) (d *daemon, release func()) {
	t.Helper()
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, false)
	d = newDaemon(t)
	path := filepath.Join(t.TempDir(), "eq.txt")
	if err := os.WriteFile(path, []byte("Filter: ON PK Fc 50 Hz Gain -6 dB Q 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.lib.Import(importer.Source{Paths: []string{path}, Rate: 48000}, "eq"); err != nil {
		t.Fatal(err)
	}
	a.Change(func(s *fakeaudio.State) { s.Rate = 96000 })
	// Another process has the library: making waits for as long as we like.
	lock, err := os.OpenFile(filepath.Join(d.dirs.Profiles(), ".lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return d, func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }
}

// Making the filters for a new sample rate takes time. Meanwhile the daemon
// answers, and "off" wins from an apply that was asked before it.
func TestTheDaemonAnswersWhileFiltersAreMade(t *testing.T) {
	d, release := slowProfile(t)
	apply := request(t, d, Request{Op: "apply", Profile: Ref{ID: "eq"}})
	select {
	case r := <-apply:
		t.Fatalf("control: the apply does not wait: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	for _, op := range []string{"status", "off"} {
		select {
		case r := <-request(t, d, Request{Op: op}):
			if r.Error != "" {
				t.Errorf("%s: %s", op, r.Error)
			}
		case <-time.After(20 * time.Second): // it would wait for ever
			t.Fatalf("%s waits", op)
		}
	}
	release()
	if r := <-apply; !strings.Contains(r.Error, "meanwhile") {
		t.Errorf("the filters were turned off later, and the apply goes on: %q", r.Error)
	}
	// The next one gets the filters for 96 kHz, and only misses the engine.
	if r := <-request(t, d, Request{Op: "apply", Profile: Ref{ID: "eq"}}); !strings.Contains(r.Error, "nonexistent") {
		t.Errorf("%q", r.Error)
	}
	if e, err := d.lib.Find("eq"); err != nil || e.Versions[0].Rates[96000] == "" {
		t.Error(e, err)
	}
}

// The same for an automatic start: the window can look, and turn it off.
func TestTheDaemonAnswersDuringAnAutomaticStart(t *testing.T) {
	d, release := slowProfile(t)
	d.saved.Active, d.starting = &Ref{"eq", 1}, time.Now()
	started := make(chan struct{})
	go func() {
		d.startOnce()
		close(started)
	}()
	select {
	case <-started:
		t.Fatal("control: the start does not wait")
	case <-time.After(300 * time.Millisecond):
	}
	for _, op := range []string{"status", "off"} {
		select {
		case r := <-request(t, d, Request{Op: op}):
			if r.Error != "" || op == "status" && r.Status.State != session.Waiting {
				t.Errorf("%s: %+v", op, r)
			}
		case <-time.After(20 * time.Second): // it would wait for ever
			release()
			t.Fatalf("%s waits", op)
		}
	}
	release()
	<-started
	if s := d.status(); s.State != session.Stopped || s.Problem != "" || !d.saved.Off {
		t.Errorf("turned off, and the start goes on: %+v", s)
	}
}

// While a profile loads, the daemon is not idle. If it ends meanwhile, for a
// logout, the filters do not come on after that.
func TestTheDaemonEndsDuringAnApply(t *testing.T) {
	d, release := slowProfile(t)
	if d.busy() {
		t.Error("control: busy with nothing")
	}
	apply := request(t, d, Request{Op: "apply", Profile: Ref{ID: "eq"}})
	for range 200 {
		d.mu.Lock()
		busy := d.busy()
		if d.mu.Unlock(); busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.mu.Lock()
	if !d.busy() {
		t.Error("idle during an apply")
	}
	d.ending = true
	d.mu.Unlock()
	release()
	if r := <-apply; !strings.Contains(r.Error, "is ending") {
		t.Errorf("the apply goes on: %q", r.Error)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy() {
		t.Error("busy for ever")
	}
}
