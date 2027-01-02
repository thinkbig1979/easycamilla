// Package daemon is the background process that keeps the filters running
// while no window is open. Clients send it one JSON request per connection.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"easycamilla/internal/analysis"
	"easycamilla/internal/atomicfile"
	"easycamilla/internal/download"
	"easycamilla/internal/engine"
	"easycamilla/internal/generator"
	"easycamilla/internal/importer"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
)

// Settings are kept in settings.json. Zero values are the defaults.
type Settings struct {
	Output   string  `json:"output,omitempty"`    // sink name, set at the first start
	NoMatch  bool    `json:"no_match,omitempty"`  // do not match loudness
	Offset   float64 `json:"offset,omitempty"`    // dB on the bypass path
	RampMs   float64 `json:"ramp_ms,omitempty"`   // fade when switching, default 40
	BufferMs int     `json:"buffer_ms,omitempty"` // playback reserve, default 80
	Engine   string  `json:"engine,omitempty"`    // default: our own download, then PATH
	// BypassLouder is the jump in dB to bypass that the user confirmed.
	BypassLouder float64 `json:"bypass_louder,omitempty"`

	AllowVirtual bool `json:"allow_virtual,omitempty"` // for tests
}

func (s Settings) check() error {
	if math.Abs(s.Offset) > 6 || s.NoMatch && s.Offset != 0 {
		return errors.New("the offset must be between -6 and 6 dB, and needs loudness matching")
	}
	if s.RampMs < 20 || s.RampMs > 1000 || s.BufferMs < 0 || s.BufferMs > 120 {
		return errors.New("the fade must be 20 to 1000 ms and the buffer 0 to 120 ms")
	}
	return nil
}

// Ref is a version of a profile.
type Ref struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// saved is what survives a restart.
type saved struct {
	Active   *Ref   `json:"active"` // the last one used
	Off      bool   `json:"off"`    // do not start it by itself
	Previous *Ref   `json:"previous"`
	Problem  string `json:"problem,omitempty"` // why the last session ended
	// Level is what the filters played last, as loaded.level, or 0 if the user
	// turned them off and agreed to the louder original sound. An automatic start
	// is not louder, and a start by hand asks. Empty: of a version that did not
	// store it.
	Level *float64 `json:"level,omitempty"`
}

// Protocol is the version of Request and Response. Raise it with each change
// that another version cannot handle: see Client.Call and serve.
const Protocol = 2

type Request struct {
	Version int         `json:"version"`
	Op      string      `json:"op"` // status, apply, start, undo, switch, set, off, leave
	Profile Ref         `json:"profile"`
	Path    engine.Path `json:"path"`
	NoMatch *bool       `json:"no_match"`
	Offset  *float64    `json:"offset"`
	Output  *string     `json:"output"`
	// Confirmed is what the user agreed to: the Louder of the question.
	Confirmed *Louder `json:"confirmed"`
}

// Louder is by how many dB something gets louder.
type Louder struct {
	Sound  float64 `json:"sound"`
	Bypass float64 `json:"bypass"`
}

// tolerance in dB: more than this above the confirmed figure asks again.
const tolerance = 1

// ask returns a question, unless nothing gets louder or the user agreed to
// this figure. Another client can change the filters while a question is open.
func (l Louder) ask(question string, confirmed *Louder) Response {
	if l == (Louder{}) || confirmed != nil && l.Sound <= confirmed.Sound+tolerance && l.Bypass <= confirmed.Bypass+tolerance {
		return Response{}
	}
	return Response{Confirm: question, Louder: l}
}

type Status struct {
	session.Status
	Profile    *Ref    `json:"profile"`
	Name       string  `json:"name"`
	Last       *Ref    `json:"last"` // what start would apply
	Previous   *Ref    `json:"previous"`
	BypassGain float64 `json:"bypass_gain"`
	Louder     float64 `json:"louder"` // dB that the sound gains without the filters
	NoMatch    bool    `json:"no_match"`
	Offset     float64 `json:"offset"`
	// Held is by how many dB the filters are softer than they would be, see hold.
	Held float64 `json:"held,omitempty"`
	// Silent explains why there is no sound while the filters are off, and what
	// to do. Fix is the request that solves it: start, or restore.
	Silent string `json:"silent,omitempty"`
	Fix    string `json:"fix,omitempty"`
	// Meanwhile says where the sound goes while the filters wait for the output.
	// Empty: nowhere.
	Meanwhile string `json:"meanwhile,omitempty"`
}

type Response struct {
	Version int    `json:"version"`
	Error   string `json:"error,omitempty"`
	// Confirm is a question: repeat the request with Louder as Confirmed.
	Confirm string `json:"confirm,omitempty"`
	Louder  Louder `json:"louder"`
	// Muted is the output that was muted for safety.
	Muted string `json:"muted,omitempty"`
	// Instead is set with an Error, if the chosen output is not connected: the
	// one that players use now. Offer is the question. After a yes, set it as
	// Output and repeat the request.
	Instead string `json:"instead,omitempty"`
	Offer   string `json:"offer,omitempty"`
	Status  Status `json:"status"`
}

type Dirs struct{ State, Config, Data string }

func DefaultDirs() (d Dirs, err error) {
	if d.State, err = system.StateDir(); err != nil {
		return d, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return d, err
	}
	get := func(env, def string) string {
		if v := os.Getenv(env); filepath.IsAbs(v) {
			return filepath.Join(v, "easycamilla")
		}
		return filepath.Join(home, def, "easycamilla")
	}
	d.Config, d.Data = get("XDG_CONFIG_HOME", ".config"), get("XDG_DATA_HOME", ".local/share")
	return d, errors.Join(os.MkdirAll(d.Config, 0o755), os.MkdirAll(d.Data, 0o755))
}

func (d Dirs) Socket() string   { return filepath.Join(d.State, "control.sock") }
func (d Dirs) Profiles() string { return filepath.Join(d.Data, "profiles") }
func (d Dirs) settings() string { return filepath.Join(d.Config, "settings.json") }
func (d Dirs) saved() string    { return filepath.Join(d.State, "active.json") }

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s is damaged: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b)
}

type loaded struct {
	ref      Ref
	profile  *importer.Profile
	analysis analysis.Result // with the hold in its Attenuation
	held     float64         // dB, see hold
}

// level is the loudness of the filtered path relative to the original sound.
func (l *loaded) level() float64 { return l.analysis.Trim + l.analysis.Attenuation }

// hold keeps an automatic start as loud as the filters were the last time: at
// another sample rate they can need less headroom, and there is nobody to ask.
// It is extra attenuation, so it counts wherever a level counts. It lasts until
// the user applies a profile.
func (d *daemon) hold(next *loaded) {
	if d.saved.Level == nil {
		return
	}
	if up := next.level() - *d.saved.Level; up > tolerance {
		next.analysis.Attenuation -= up
		next.held = up
	}
}

// HeldText explains Status.Held.
func HeldText(db float64) string {
	return fmt.Sprintf("The sound is kept %.0f dB softer. The filters came on by themselves, and would be louder than the last time.", db)
}

type daemon struct {
	dirs     Dirs
	lib      *library.Library
	mu       sync.Mutex // one request at a time
	settings Settings
	saved    saved
	sess     *session.Session
	active   *loaded
	starting time.Time     // start the last profile, trying since then; zero: no
	guard    *system.Guard // while the filters are gone by a restart of PipeWire
	leaving  bool          // the program is being removed
	wishes   int           // counts the requests that turn the filters on or off
	loading  int           // requests that load a profile now
	ending   bool          // the process is about to end
}

// busy reports whether the process must stay.
func (d *daemon) busy() bool { return d.sess != nil || !d.starting.IsZero() || d.loading > 0 }

// settled ends the attempts to start: it worked, or nobody wants it any more.
func (d *daemon) settled() {
	d.starting = time.Time{}
	if d.guard != nil {
		d.guard.Stop()
		d.guard = nil
	}
}

// Doctor checks the computer with the engine and output from the settings.
func Doctor(d Dirs) ([]system.Finding, error) {
	var s Settings
	err := readJSON(d.settings(), &s)
	list := system.Doctor(d.engine(s), s.Output)
	if engine := slices.IndexFunc(list, func(f system.Finding) bool { return f.Engine && !f.OK }); engine < 0 {
		f := system.Finding{What: "CamillaDSP is closed to other programs", OK: true, Optional: true}
		if err := session.CheckSeal(d.engine(s)); err != nil {
			f.OK, f.Detail, f.Fix = false, err.Error(), OpenText+" Closing it needs Linux 5.7 or later, and permission for a program to look into the programs it started."
		}
		list = append(list, f)
	}
	return list, err
}

// OpenText explains Status.Open.
const OpenText = "Other programs on this computer can control CamillaDSP: they can change the sound, and write files in your name. The filters work as usual."

// engine finds CamillaDSP. It is looked up at every start, because it can be
// installed while we run.
func (d Dirs) engine(s Settings) string {
	if s.Engine != "" {
		return s.Engine
	}
	if own := download.EnginePath(d.Data); exists(own) {
		return own
	}
	if path, err := exec.LookPath("camilladsp"); err == nil {
		return path
	}
	// A desktop session may not have this folder in its PATH.
	if home, err := os.UserHomeDir(); err == nil && exists(filepath.Join(home, ".local/bin/camilladsp")) {
		return filepath.Join(home, ".local/bin/camilladsp")
	}
	return "camilladsp"
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// Outputs lists the devices that can be chosen.
func Outputs(d Dirs) ([]system.Output, error) {
	var s Settings
	_ = readJSON(d.settings(), &s)
	all, err := system.Outputs()
	return slices.DeleteFunc(all, func(o system.Output) bool { return !o.Hardware && !s.AllowVirtual }), err
}

// OfflineStatus is for clients that find no daemon running.
func OfflineStatus(d Dirs) Status {
	var c Settings
	var s saved
	_, _ = readJSON(d.settings(), &c), readJSON(d.saved(), &s)
	return Status{Status: session.Status{State: session.Stopped, Problem: s.Problem, Output: c.Output}, Last: s.Active, Previous: s.Previous, NoMatch: c.NoMatch, Offset: c.Offset}.explained()
}

// explained adds why there is no sound, if that is our doing.
func (s Status) explained() Status {
	if s.State != session.Stopped {
		return s // and no commands for it
	}
	switch why, _ := system.FindSilence(); {
	case why.Stuck:
		s.Silent, s.Fix = "The background process was stopped. Turn the filters on again, or restore the normal sound: it comes back muted, because it can be much louder.", "restore"
	case why.Muted != "":
		s.Silent, s.Fix = why.Muted+" is muted for safety, because sound without the filters can be much louder. Turn the filters on again, or turn the volume down and unmute it in the sound settings.", "start"
	}
	return s
}

// meanwhile tells where the sound goes until the output is there.
func meanwhile() string {
	name, muted, byUs := system.Elsewhere()
	switch {
	case name == "":
		return ""
	case byUs:
		return "Until then, " + name + " is muted for safety, because sound without the filters can be much louder. To listen without them, turn the volume down and unmute it in the sound settings."
	case muted:
		return "Until then, " + name + " is muted, and has no filters."
	}
	return "Until then, sound plays on " + name + ", without the filters."
}

const idleTime = 30 * time.Second

// Run serves until ctx ends, or until the filters have been off for a while.
func Run(ctx context.Context, dirs Dirs) error {
	lock, err := os.OpenFile(filepath.Join(dirs.State, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("already running")
	}
	d := &daemon{dirs: dirs}
	if d.lib, err = library.Open(dirs.Profiles()); err != nil {
		return err
	}
	if err := readJSON(dirs.settings(), &d.settings); err != nil {
		return err
	}
	if d.settings.RampMs == 0 {
		d.settings.RampMs = 40
	}
	if d.settings.BufferMs == 0 {
		d.settings.BufferMs = 80
	}
	if err := d.settings.check(); err != nil {
		return fmt.Errorf("%s: %w", dirs.settings(), err)
	}
	if err := readJSON(dirs.saved(), &d.saved); err != nil {
		// Losing the last choice is no reason not to start.
		fmt.Fprintln(os.Stderr, err)
		d.saved = saved{}
	}
	_ = os.Remove(dirs.Socket()) // ours: we hold the lock
	l, err := net.Listen("unix", dirs.Socket())
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(dirs.Socket(), 0o600); err != nil {
		return err
	}
	requests := make(chan struct{}, 1)
	go func() {
		for {
			c, err := l.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			} else if err != nil {
				time.Sleep(100 * time.Millisecond) // out of files, for example
				continue
			}
			go func() {
				d.serve(c)
				select {
				case requests <- struct{}{}:
				default:
				}
			}()
		}
	}()
	d.mu.Lock()
	if d.saved.Active != nil && !d.saved.Off {
		d.starting = time.Now()
		d.start()
	}
	d.mu.Unlock()
	idle := time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		var ended <-chan struct{}
		d.mu.Lock()
		if d.sess != nil {
			ended = d.sess.Done()
		}
		d.mu.Unlock()
		select {
		case <-ended:
			// At once: after a restart of PipeWire, players have no filters now.
			d.mu.Lock()
			d.collect()
			d.start()
			d.mu.Unlock()
		case <-ctx.Done():
			d.mu.Lock()
			defer d.mu.Unlock()
			d.ending = true
			if d.sess != nil {
				// Logout or shutdown. Muted, and unmuted again at the next start.
				_, err := d.sess.Stop(false)
				return err
			}
			return nil
		case <-requests:
			idle = time.Now()
			d.mu.Lock()
			leaving := d.leaving
			d.mu.Unlock()
			if leaving {
				return nil
			}
		case <-tick.C:
			d.mu.Lock()
			d.collect()
			d.start()
			if d.sess == nil {
				system.CheckMuted()
			}
			if d.busy() {
				idle = time.Now()
			}
			d.ending = time.Since(idle) > idleTime // under the lock, so no request can start now
			ending := d.ending
			d.mu.Unlock()
			if ending {
				return nil
			}
		}
	}
}

// start makes one attempt to start the last profile, if that is wanted. After
// login it can take a while before the audio system is ready. Another failure
// than that is tried again for a while, and then reported. d.mu is held, but not
// while the profile loads.
func (d *daemon) start() {
	if d.starting.IsZero() {
		return
	}
	if d.sess == nil {
		// Before the profile is read, because that takes time and this can last.
		// Both can come back at any time, so there is no end to it.
		out := d.settings.Output
		if ok, err := system.Present(out); err != nil {
			d.saved.Problem = "PipeWire does not answer"
			d.starting = time.Now()
			return
		} else if !ok && out != "" {
			d.saved.Problem = fmt.Sprintf("output %q: %v", out, system.ErrNoOutput)
			d.starting = time.Now()
			return
		}
		// As in applyAside: requests are answered while it loads, and win.
		wish := d.wishes
		next, err := d.loadAside(*d.saved.Active)
		if d.wishes != wish || d.sess != nil || d.starting.IsZero() {
			return // the next round looks again, if it is still wanted
		}
		if err == nil && d.saved.Level == nil {
			err = errors.New("it is not known how loud the filters were the last time")
		}
		if err == nil {
			_, err = d.use(next, nil, true)
		}
		if errors.Is(err, system.ErrNoOutput) {
			d.saved.Problem = err.Error()
			return
		} else if err != nil && time.Since(d.starting) < idleTime {
			return
		} else if err != nil {
			d.problem(err)
		}
	}
	d.settled()
}

func (d *daemon) problem(err error) {
	fmt.Fprintln(os.Stderr, err)
	d.saved.Problem = err.Error()
	if err := writeJSON(d.dirs.saved(), d.saved); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// collect notices that the session ended by itself.
func (d *daemon) collect() {
	if d.sess == nil {
		return
	}
	select {
	case <-d.sess.Done():
		muted, err := d.sess.Result()
		d.sess, d.active = nil, nil
		if errors.Is(err, session.ErrRouteLost) {
			d.problem(err)
			d.starting = time.Now()
			if d.guard == nil {
				d.guard = system.StartGuard()
			}
			return
		}
		if muted != "" {
			err = errors.Join(err, fmt.Errorf("%s is muted for safety", muted))
		}
		if err != nil {
			d.problem(err)
		}
	default:
	}
}

func (d *daemon) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var q Request
	if err := json.NewDecoder(c).Decode(&q); err != nil {
		return
	}
	d.mu.Lock()
	d.collect()
	var r Response
	var err error
	if q.Version != Protocol && q.Op != "status" && q.Op != "switch" {
		err = errors.New("this window or command is from another version of EasyCamilla. Close it and open it again")
	} else {
		r, err = d.handle(q)
	}
	if r.Version = Protocol; err != nil {
		r.Error = err.Error()
	}
	r.Status = d.status()
	d.mu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = json.NewEncoder(c).Encode(r)
}

func (d *daemon) status() Status {
	s := Status{Status: session.Status{State: session.Stopped, Problem: d.saved.Problem}, Last: d.saved.Active, Previous: d.saved.Previous,
		NoMatch: d.settings.NoMatch, Offset: d.settings.Offset}
	if d.sess != nil {
		s.Status = d.sess.Status()
	} else {
		s.Output = d.settings.Output
	}
	if d.sess == nil && !d.starting.IsZero() {
		s.State, s.Output, s.Profile = session.Waiting, d.settings.Output, d.saved.Active
		list, _ := d.lib.List()
		for _, e := range list {
			if e.ID == s.Profile.ID {
				s.Name = e.Name
			}
		}
		s.Meanwhile = meanwhile()
	}
	if d.active != nil {
		s.Profile, s.Name = &d.active.ref, d.active.profile.Name
		s.BypassGain = generator.BypassGain(d.active.analysis, d.options(d.settings))
		s.Louder, s.Held = -d.active.level(), d.active.held
	}
	return s.explained()
}

func (d *daemon) options(s Settings) generator.Options {
	return generator.Options{RampMs: s.RampMs, BypassOffset: s.Offset, NoMatch: s.NoMatch, ChunkSize: 1024}
}

func (d *daemon) handle(q Request) (Response, error) {
	if slices.Contains([]string{"apply", "start", "undo", "off", "leave"}, q.Op) {
		d.wishes++
	}
	switch q.Op {
	case "status":
		return Response{}, nil
	case "apply":
		return d.applyAside(q.Profile, q.Confirmed)
	case "start":
		if d.saved.Active == nil {
			return Response{}, errors.New("no profile was used yet")
		}
		return d.applyAside(*d.saved.Active, q.Confirmed)
	case "undo":
		if d.saved.Previous == nil {
			return Response{}, errors.New("there is no previous profile")
		}
		return d.applyAside(*d.saved.Previous, q.Confirmed)
	case "set":
		return d.set(q)
	case "switch":
		if d.sess == nil {
			return Response{}, errors.New("the filters are off")
		}
		if q.Path != "" && q.Path != engine.Filtered && q.Path != engine.Bypassed {
			return Response{}, fmt.Errorf("unknown path %q", q.Path)
		}
		return Response{}, d.sess.Switch(q.Path)
	case "off":
		return d.off(q.Confirmed, false)
	case "leave":
		r, err := d.off(nil, true)
		d.leaving = err == nil
		return r, err
	}
	return Response{}, fmt.Errorf("unknown request %q", q.Op)
}

// loudnessStep is the increase in dB that needs a confirmation.
const loudnessStep = 3

// load reads and analyses a profile, for the rate of the running filters, or
// else of the audio system. It does not use the state of the daemon, because
// it can take a second: a text file at a new rate needs new filters.
func load(lib *library.Library, ref Ref, rate int) (*loaded, error) {
	if rate == 0 {
		// Zero if unknown. The start of the session then reports the problem.
		rate, _ = system.GraphRate()
	}
	p, e, err := lib.LoadAt(ref.ID, ref.Version, rate)
	if err != nil {
		return nil, err
	}
	if ref.Version == 0 {
		ref.Version = e.Current
	}
	if n := len(p.Channels); n != 2 {
		return nil, fmt.Errorf("only stereo is supported, %s has %d channels", e.Name, n)
	}
	return &loaded{ref: ref, profile: p, analysis: analysis.Analyse(p)}, nil
}

// atImport is load for the sample rate of the import.
func atImport(lib *library.Library, ref Ref) (*loaded, error) {
	p, _, err := lib.Load(ref.ID, ref.Version)
	if err != nil {
		return nil, err
	}
	return &loaded{ref: ref, profile: p, analysis: analysis.Analyse(p)}, nil
}

// loadAside is load without d.mu, which is held before and after it. If it is
// not stored how loud the last profile was, that is calculated too: a version
// that did not store it could only play at the rate of the import.
func (d *daemon) loadAside(ref Ref) (*loaded, error) {
	rate, last := d.rate(), d.saved
	d.mu.Unlock()
	next, err := load(d.lib, ref, rate)
	var level *float64
	if err == nil && last.Active != nil && last.Level == nil {
		if l, err := atImport(d.lib, *last.Active); err == nil {
			v := l.level()
			level = &v
		}
	}
	d.mu.Lock()
	if d.saved.Level == nil && d.saved.Active == last.Active {
		d.saved.Level = level
	}
	return next, err
}

// rate is that of the running filters, zero if there are none.
func (d *daemon) rate() int {
	if d.active == nil {
		return 0
	}
	return d.active.profile.Rate
}

// applyAside is apply for a request. Others are answered while it loads. The
// latest wish counts: an "off" that came later must not be undone.
func (d *daemon) applyAside(ref Ref, confirmed *Louder) (Response, error) {
	if d.ending {
		return Response{}, errors.New("the background process is ending. Try again")
	}
	if r, err := d.outputGone(); err != nil {
		return r, err
	}
	wish := d.wishes
	d.loading++
	next, err := d.loadAside(ref)
	d.loading--
	d.collect()
	if d.ending {
		return Response{}, errors.New("this was not applied, because the background process is ending. Try again")
	}
	if err != nil {
		return Response{}, err
	}
	if d.wishes != wish {
		return Response{}, errors.New("this was not applied, because something else was asked meanwhile")
	}
	return d.use(next, confirmed, false)
}

// outputGone is an error if the filters are to be turned on, and the chosen
// output is not connected. The answer then offers the one that players use now,
// if the filters can play there. It is a question, because a correction for one
// device can sound wrong on another.
func (d *daemon) outputGone() (r Response, err error) {
	name := d.settings.Output
	if d.sess != nil || name == "" {
		return r, nil
	}
	if ok, err := system.Present(name); ok || err != nil {
		return r, nil // the start reports what else is wrong
	}
	gone := system.ShortName(name) + " is not connected."
	if now, err := system.DefaultSink(); err == nil && system.CheckOutput(now, d.settings.AllowVirtual) == nil {
		label, _, _ := system.Elsewhere()
		r.Instead, r.Offer = now, fmt.Sprintf("%s Your sound now goes to %s. Use the filters there?", gone, label)
	}
	return r, errors.New(gone + " Connect it, or choose another output")
}

// use turns on the filters of a loaded profile.
func (d *daemon) use(next *loaded, confirmed *Louder, auto bool) (r Response, err error) {
	name := next.profile.Name
	if d.sess != nil && next.profile.Rate != d.active.profile.Rate {
		return r, fmt.Errorf("%s is for %d Hz, the filters run at %d Hz", name, next.profile.Rate, d.active.profile.Rate)
	}
	if auto {
		d.hold(next)
	}
	settings := d.settings
	jump, need, question := d.jump(next, settings), Louder{}, ""
	if d.sess != nil {
		if up := next.level() - d.active.level(); up > loudnessStep {
			need.Sound, question = up, fmt.Sprintf("%s is about %.0f dB louder than the current profile.", name, up)
			if next.ref == d.active.ref { // it was held
				question = fmt.Sprintf("%s will be about %.0f dB louder than now.", name, up)
			}
		}
	} else if !auto && d.saved.Level != nil {
		if up := next.level() - *d.saved.Level; up > loudnessStep {
			need.Sound, question = up, fmt.Sprintf("%s is about %.0f dB louder than the filters were the last time.", name, up)
		}
	}
	if jump > settings.BypassLouder+tolerance {
		if auto {
			// Nobody to ask.
			fmt.Fprintln(os.Stderr, "loudness matching is on again: the jump to bypass was not confirmed for this profile")
			settings.NoMatch, settings.Offset, settings.BypassLouder, jump = false, 0, 0, 0
			d.settings = settings
			if err := writeJSON(d.dirs.settings(), settings); err != nil {
				return r, err
			}
		} else {
			need.Bypass = jump
			question = strings.TrimSpace(question + fmt.Sprintf(" With your settings, bypass will be %.1f dB louder than the filters of %s.", jump, name))
		}
	}
	if r = need.ask(question, confirmed); r.Confirm != "" {
		return r, nil
	}
	settings.BypassLouder = max(settings.BypassLouder, jump)
	config, err := generator.Config(next.profile, next.analysis, d.options(settings))
	if err != nil {
		return r, err
	}
	return r, d.play(next, auto, func() error {
		if d.sess == nil {
			d.sess, err = session.Start(session.Options{Engine: d.dirs.engine(d.settings), Output: d.settings.Output, AllowVirtual: d.settings.AllowVirtual,
				Buffer: time.Duration(d.settings.BufferMs) * time.Millisecond, Rate: next.profile.Rate, Auto: auto}, config)
			if err != nil {
				d.sess = nil
				return err
			}
		} else if err := d.sess.Apply(config, false); err != nil {
			d.collect()
			return err
		}
		if settings.Output == "" {
			// Remember the device: after a reboot the default can be another one.
			settings.Output = d.sess.Status().Output
		}
		return nil
	}, func() error {
		if settings == d.settings {
			return nil
		}
		d.settings = settings
		return writeJSON(d.dirs.settings(), settings)
	})
}

// play makes the sound of a profile, and remembers it. If the process dies at
// any moment, the lower one of the old and the new level is stored: a level is a
// limit for every profile, so it does not matter which of the two is stored then.
// after runs once the sound is there.
func (d *daemon) play(next *loaded, auto bool, sound func() error, after ...func() error) error {
	old, level := d.saved.Level, next.level()
	if auto && old != nil {
		level = min(level, *old) // within the tolerance, it must not creep up
	}
	if old != nil && level < *old {
		d.saved.Level = &level
		if err := writeJSON(d.dirs.saved(), d.saved); err != nil {
			d.saved.Level = old
			return err
		}
	}
	if err := sound(); err != nil {
		if d.saved.Level != old {
			d.saved.Level = old
			err = errors.Join(err, writeJSON(d.dirs.saved(), d.saved))
		}
		return err
	}
	d.active = next
	if old := d.saved.Active; old != nil && *old != next.ref {
		d.saved.Previous = old
	}
	d.saved.Active, d.saved.Level, d.saved.Off, d.saved.Problem = &next.ref, &level, false, ""
	d.settled()
	var err error
	for _, f := range after {
		err = errors.Join(err, f())
	}
	return errors.Join(err, writeJSON(d.dirs.saved(), d.saved))
}

// jump is how much louder bypass is than with matched loudness, in dB.
func (d *daemon) jump(l *loaded, s Settings) float64 {
	return max(0, generator.BypassGain(l.analysis, d.options(s))-generator.BypassGain(l.analysis, d.options(Settings{})))
}

func (d *daemon) set(q Request) (r Response, err error) {
	next := d.settings
	if q.NoMatch != nil {
		if next.NoMatch = *q.NoMatch; next.NoMatch {
			next.Offset = 0
		}
	}
	if q.Offset != nil {
		next.Offset = *q.Offset
	}
	if q.Output != nil && *q.Output != next.Output {
		if err := system.CheckOutput(*q.Output, next.AllowVirtual); err != nil {
			return r, err
		}
		if d.sess != nil {
			if err := d.sess.SetOutput(*q.Output); err != nil {
				d.collect()
				return r, err
			}
		}
		next.Output = *q.Output
		// Saved at once: the rest of the request can still fail or ask something.
		d.settings.Output = next.Output
		if err := writeJSON(d.dirs.settings(), d.settings); err != nil {
			return r, err
		}
		if q.NoMatch == nil && q.Offset == nil {
			return r, nil
		}
	}
	if err := next.check(); err != nil {
		return r, err
	}
	// While the filters are off, the question is about the last profile. Without
	// one, the first profile asks.
	profile := d.active
	if profile == nil && d.saved.Active != nil {
		if l, err := atImport(d.lib, *d.saved.Active); err == nil {
			profile = l
		}
	}
	next.BypassLouder = 0
	if profile != nil {
		gain := func(s Settings) float64 { return generator.BypassGain(profile.analysis, d.options(s)) }
		if up := gain(next) - gain(d.settings); up > 0 {
			if r = (Louder{Bypass: up}).ask(fmt.Sprintf("Bypass will be %.1f dB louder.", up), q.Confirmed); r.Confirm != "" {
				return r, nil
			}
		}
		next.BypassLouder = d.jump(profile, next)
	}
	if d.sess != nil {
		config, err := generator.Config(d.active.profile, d.active.analysis, d.options(next))
		if err != nil {
			return r, err
		}
		if err := d.sess.Apply(config, true); err != nil {
			d.collect()
			return r, err
		}
	}
	d.settings = next
	return r, writeJSON(d.dirs.settings(), d.settings)
}

// askOff asks before the filters go off, if that is louder. device is what the
// output that players go back to adds to it.
func askOff(filters, device float64, confirmed *Louder) Response {
	up := filters + device
	if up < 1 {
		return Response{}
	}
	question := fmt.Sprintf("Without the filters, sound will be about %.0f dB louder.", up)
	if math.Abs(device) >= 0.5 {
		question = fmt.Sprintf("The sound goes back to another output, without the filters. It will be about %.0f dB louder.", up)
	}
	return Louder{Sound: up}.ask(question, confirmed)
}

// mayBeLoud decides whether the output stays unmuted at off. If not known how
// much louder it gets, or if nobody can answer the question, it does not.
func mayBeLoud(question Response, unknown error, quiet bool) (Response, bool) {
	if unknown != nil || quiet && question.Confirm != "" {
		return Response{}, false
	}
	return question, true
}

// heardOriginal reports whether an off gave the user the louder original sound,
// after a yes to this question. Empty: there was nothing to ask.
func heardOriginal(question Response, loud bool, muted string, err error) bool {
	return question.Confirm != "" && loud && muted == "" && err == nil
}

// off restores the normal sound. quiet mutes it where off would ask.
func (d *daemon) off(confirmed *Louder, quiet bool) (r Response, err error) {
	if d.sess == nil {
		d.saved.Off = true
		d.settled()
		return r, writeJSON(d.dirs.saved(), d.saved)
	}
	loud, question := true, Response{}
	if d.sess.Status().InUse {
		device, err := d.sess.Louder()
		question = askOff(-d.active.level(), device, nil)
		if r, loud = mayBeLoud(askOff(-d.active.level(), device, confirmed), err, quiet); r.Confirm != "" {
			return r, nil
		}
	}
	r.Muted, err = d.sess.Stop(loud)
	d.sess, d.active = nil, nil
	d.saved.Off = true
	if heardOriginal(question, loud, r.Muted, err) {
		d.saved.Level = new(float64)
	}
	return r, errors.Join(err, writeJSON(d.dirs.saved(), d.saved))
}

// Call sends one request. It fails with ErrNotRunning if there is no daemon.
func Call(dirs Dirs, q Request) (Response, error) {
	var r Response
	q.Version = Protocol
	c, err := net.DialTimeout("unix", dirs.Socket(), time.Second)
	if err != nil {
		return r, ErrNotRunning
	}
	defer c.Close()
	// Longer than the slowest request: a start that fails.
	_ = c.SetDeadline(time.Now().Add(90 * time.Second))
	if err := json.NewEncoder(c).Encode(q); err != nil {
		return r, err
	}
	if err := json.NewDecoder(c).Decode(&r); err != nil {
		return r, fmt.Errorf("no answer from the background process: %w", err)
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

var ErrNotRunning = errors.New("the filters are off")
