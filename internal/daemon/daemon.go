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
}

type Request struct {
	Op      string      `json:"op"` // status, apply, start, undo, switch, set, off
	Profile Ref         `json:"profile"`
	Path    engine.Path `json:"path"`
	NoMatch *bool       `json:"no_match"`
	Offset  *float64    `json:"offset"`
	Output  *string     `json:"output"`
	// Louder confirms a change that makes the sound louder.
	Louder bool `json:"louder"`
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
}

type Response struct {
	Error string `json:"error,omitempty"`
	// Confirm is a question: repeat the request with Louder set.
	Confirm string `json:"confirm,omitempty"`
	// Muted is the output that was muted for safety.
	Muted  string `json:"muted,omitempty"`
	Status Status `json:"status"`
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
	analysis analysis.Result
}

// level is the loudness of the filtered path relative to the original sound.
func (l *loaded) level() float64 { return l.analysis.Trim + l.analysis.Attenuation }

type daemon struct {
	dirs     Dirs
	lib      *library.Library
	mu       sync.Mutex // one request at a time
	settings Settings
	saved    saved
	sess     *session.Session
	active   *loaded
	starting time.Time // start the last profile, trying since then; zero: no
}

// Doctor checks the computer with the engine and output from the settings.
func Doctor(d Dirs) ([]system.Finding, error) {
	var s Settings
	err := readJSON(d.settings(), &s)
	return system.Doctor(d.engine(s), s.Output), err
}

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
	return Status{Status: session.Status{State: session.Stopped, Problem: s.Problem, Output: c.Output}, Last: s.Active, Previous: s.Previous, NoMatch: c.NoMatch, Offset: c.Offset}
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
		select {
		case <-ctx.Done():
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.sess != nil {
				// Logout or shutdown. Muted, and unmuted again at the next start.
				_, err := d.sess.Stop(false)
				return err
			}
			return nil
		case <-requests:
			idle = time.Now()
		case <-tick.C:
			d.mu.Lock()
			d.collect()
			d.start()
			if d.sess == nil {
				system.CheckMuted()
			}
			running := d.sess != nil || !d.starting.IsZero()
			d.mu.Unlock()
			if running {
				idle = time.Now()
			} else if time.Since(idle) > idleTime {
				return nil
			}
		}
	}
}

// start makes one attempt to start the last profile, if that is wanted. After
// login it can take a while before the audio system is ready. An output that
// is not connected can come at any time.
func (d *daemon) start() {
	if d.starting.IsZero() {
		return
	}
	if d.sess == nil {
		_, err := d.apply(*d.saved.Active, true, true)
		if errors.Is(err, system.ErrNoOutput) {
			d.saved.Problem = err.Error()
			return
		} else if err != nil && time.Since(d.starting) < idleTime {
			return
		} else if err != nil {
			d.problem(err)
		}
	}
	d.starting = time.Time{}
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
	r, err := d.handle(q)
	if err != nil {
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
		s.State, s.Output = session.Waiting, d.settings.Output
	}
	if d.active != nil {
		s.Profile, s.Name = &d.active.ref, d.active.profile.Name
		s.BypassGain = generator.BypassGain(d.active.analysis, d.options(d.settings))
		s.Louder = -d.active.level()
	}
	return s
}

func (d *daemon) options(s Settings) generator.Options {
	return generator.Options{RampMs: s.RampMs, BypassOffset: s.Offset, NoMatch: s.NoMatch, ChunkSize: 1024}
}

func (d *daemon) handle(q Request) (Response, error) {
	switch q.Op {
	case "status":
		return Response{}, nil
	case "apply":
		return d.apply(q.Profile, q.Louder, false)
	case "start":
		if d.saved.Active == nil {
			return Response{}, errors.New("no profile was used yet")
		}
		return d.apply(*d.saved.Active, q.Louder, false)
	case "undo":
		if d.saved.Previous == nil {
			return Response{}, errors.New("there is no previous profile")
		}
		return d.apply(*d.saved.Previous, q.Louder, false)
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
		return d.off(q.Louder)
	}
	return Response{}, fmt.Errorf("unknown request %q", q.Op)
}

// loudnessStep is the increase in dB that needs a confirmation.
const loudnessStep = 3

func (d *daemon) apply(ref Ref, louder, auto bool) (r Response, err error) {
	next := &loaded{ref: ref}
	var e library.Entry
	if next.profile, e, err = d.lib.Load(ref.ID, ref.Version); err != nil {
		return r, err
	}
	if ref.Version == 0 {
		next.ref.Version = e.Current
	}
	if n := len(next.profile.Channels); n != 2 {
		return r, fmt.Errorf("only stereo is supported, %s has %d channels", e.Name, n)
	}
	next.analysis = analysis.Analyse(next.profile)
	config, err := generator.Config(next.profile, next.analysis, d.options(d.settings))
	if err != nil {
		return r, err
	}
	if d.sess == nil {
		d.sess, err = session.Start(session.Options{Engine: d.dirs.engine(d.settings), Output: d.settings.Output, AllowVirtual: d.settings.AllowVirtual,
			Buffer: time.Duration(d.settings.BufferMs) * time.Millisecond, Rate: next.profile.Rate, Auto: auto}, config)
		if err != nil {
			d.sess = nil
			return r, err
		}
	} else {
		if next.profile.Rate != d.active.profile.Rate {
			return r, fmt.Errorf("%s is for %d Hz, the filters run at %d Hz", e.Name, next.profile.Rate, d.active.profile.Rate)
		}
		if up := next.level() - d.active.level(); up > loudnessStep && !louder {
			return Response{Confirm: fmt.Sprintf("%s is about %.0f dB louder than the current profile.", e.Name, up)}, nil
		}
		if err := d.sess.Apply(config, false); err != nil {
			d.collect()
			return r, err
		}
	}
	if d.settings.Output == "" {
		// Remember the device: after a reboot the default can be another one.
		d.settings.Output = d.sess.Status().Output
		err = writeJSON(d.dirs.settings(), d.settings)
	}
	d.active = next
	if old := d.saved.Active; old != nil && *old != next.ref {
		d.saved.Previous = old
	}
	d.saved.Active, d.saved.Off, d.saved.Problem = &next.ref, false, ""
	d.starting = time.Time{}
	return r, errors.Join(err, writeJSON(d.dirs.saved(), d.saved))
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
	if d.sess != nil {
		up := generator.BypassGain(d.active.analysis, d.options(next)) - generator.BypassGain(d.active.analysis, d.options(d.settings))
		if up > 0 && !q.Louder {
			return Response{Confirm: fmt.Sprintf("Bypass will be %.1f dB louder.", up)}, nil
		}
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

func (d *daemon) off(louder bool) (r Response, err error) {
	if d.sess == nil {
		d.saved.Off, d.starting = true, time.Time{}
		return r, writeJSON(d.dirs.saved(), d.saved)
	}
	if up := -d.active.level(); up >= 1 && !louder && d.sess.Status().InUse {
		return Response{Confirm: fmt.Sprintf("Without the filters, sound will be about %.0f dB louder.", up)}, nil
	}
	r.Muted, err = d.sess.Stop(true)
	d.sess, d.active = nil, nil
	d.saved.Off = true
	return r, errors.Join(err, writeJSON(d.dirs.saved(), d.saved))
}

// Call sends one request. It fails with ErrNotRunning if there is no daemon.
func Call(dirs Dirs, q Request) (Response, error) {
	var r Response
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
