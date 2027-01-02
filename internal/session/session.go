// Package session keeps the filters running: it owns the audio route and the
// engine, applies configurations, and recovers from interruptions.
package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"easycamilla/internal/engine"
	"easycamilla/internal/system"
)

type Options struct {
	Engine       string // CamillaDSP program
	Output       string // sink name, empty for the current default
	AllowVirtual bool   // for tests
	Buffer       time.Duration
	Rate         int
	Auto         bool // not started by the user: after login, or after a restart of PipeWire
}

type State string

const (
	Running State = "running"
	Waiting State = "waiting for the output device" // players are silent
	Stopped State = "stopped"
)

type Status struct {
	State    State       `json:"state"`
	Path     engine.Path `json:"path"`
	InUse    bool        `json:"in_use"` // players are sent to the filters
	Output   string      `json:"output"`
	Clipped  int         `json:"clipped"`
	Dropouts int         `json:"dropouts"`
	Restarts int         `json:"restarts"`
	Problem  string      `json:"problem,omitempty"` // the last one, also if it was solved
	// VolumeProblem is set as long as the output does not take the volume or mute.
	VolumeProblem string `json:"volume_problem,omitempty"`
	// Open is why CamillaDSP could not be closed to other programs, see seal.
	Open string `json:"open,omitempty"`
}

// ErrRouteLost means that PipeWire was restarted. Starting again helps.
var ErrRouteLost = errors.New("the audio system was restarted")

var errFatal = errors.New("the filters have stopped")

var errStopped = errors.New("the filters are not running")

// Session runs in one goroutine; do hands work to it.
type Session struct {
	opts   Options
	route  *system.Route
	proc   *process
	client *engine.Client
	config []byte

	work chan func()
	done chan struct{}
	// Only used by the goroutine of run.
	quit     *bool // set by Stop: may the output stay unmuted?
	fatal    error
	restarts []time.Time

	mu     sync.Mutex
	status Status
	muted  string
	err    error
}

// Start routes players through the filters.
func Start(o Options, config []byte) (*Session, error) {
	s := &Session{opts: o, config: config, work: make(chan func()), done: make(chan struct{})}
	ready := make(chan error, 1)
	go s.run(ready)
	if err := <-ready; err != nil {
		<-s.done
		return nil, s.err // with this error, and what went wrong after it
	}
	return s, nil
}

// Done is closed when the session has ended and the route is restored.
func (s *Session) Done() <-chan struct{} { return s.done }

// Result tells, after Done, why the session failed and which output was muted.
func (s *Session) Result() (muted string, err error) { return s.muted, s.err }

func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Session) update(f func(*Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.status)
}

func (s *Session) do(f func() error) error {
	result := make(chan error, 1)
	select {
	case s.work <- func() { result <- f() }:
		err := <-result
		if errors.Is(err, errFatal) {
			<-s.done // so that the status is final
		}
		return err
	case <-s.done:
		return errStopped
	}
}

// Switch opens one path. An empty path means the other one.
func (s *Session) Switch(to engine.Path) error {
	return s.do(func() error {
		if s.client == nil {
			return errors.New(string(Waiting))
		}
		if to == "" {
			now, err := s.client.Active()
			if err != nil {
				return err
			}
			if to = engine.Bypassed; now == engine.Bypassed {
				to = engine.Filtered
			}
		}
		if err := s.client.Switch(to); err != nil {
			return s.recover(err)
		}
		s.update(func(t *Status) { t.Path = to })
		return nil
	})
}

// Apply replaces the configuration. After an error the old one is active,
// unless the session has ended.
func (s *Session) Apply(config []byte, keepPath bool) error {
	return s.do(func() error {
		if s.client == nil {
			return errors.New(string(Waiting))
		}
		path := engine.Filtered
		if keepPath {
			path = s.Status().Path
		}
		if err := s.client.Replace(s.config, config, path); err != nil {
			s.update(func(t *Status) { t.Path = engine.Filtered }) // if the old one is back
			if s.client.Confirm(s.config) != nil || errors.Is(err, engine.ErrSilent) {
				return errors.Join(err, s.recover(err))
			}
			return err
		}
		s.config = config
		s.proc.clear() // clipping and dropouts belong to the old filters
		s.update(func(t *Status) { t.Path, t.Clipped, t.Dropouts = path, 0, 0 })
		return nil
	})
}

// SetOutput plays on another device. Players are silent for a moment. After an
// error the old device is used again.
func (s *Session) SetOutput(name string) error {
	return s.do(func() error {
		old := s.route.Output
		if name == old {
			return nil
		}
		level, err := s.route.Level()
		if err != nil {
			return err
		}
		move := func(to string) error {
			s.stopEngine()
			if err := s.route.SetOutput(to, level); err != nil {
				return err
			}
			return s.startEngine()
		}
		if err := move(name); err != nil {
			if back := move(old); back != nil {
				return errors.Join(err, s.recover(back))
			}
			return err
		}
		s.update(func(t *Status) { t.Output, t.Problem = name, "" })
		return nil
	})
}

// Louder is how much louder the device is that players go back to, in dB. It
// does not count the filters.
func (s *Session) Louder() (db float64, err error) {
	err = s.do(func() (err error) { db, err = s.route.Louder(); return err })
	return db, err
}

// Stop ends the session. Only if loud is set does the output stay unmuted,
// because sound without the filters can be louder.
func (s *Session) Stop(loud bool) (muted string, err error) {
	_ = s.do(func() error { s.quit = &loud; return nil })
	<-s.done
	return s.muted, s.err
}

func (s *Session) run(ready chan<- error) {
	// Pdeathsig of the engine follows the thread that starts it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(s.done)
	err := s.open()
	ready <- err
	if err == nil {
		err = s.loop()
	}
	// Players first, then the engine: the other way round is a gap.
	loud := err == nil && s.quit != nil && *s.quit
	if s.route != nil {
		muted, e := s.route.Close(!loud, errors.Is(err, ErrRouteLost))
		if e != nil {
			e = fmt.Errorf("players stay silent, run: easycamilla restore (%w)", e)
		}
		s.muted, err = muted, errors.Join(err, e)
	}
	s.stopEngine()
	s.err = err
	s.update(func(t *Status) { t.State, t.Path, t.InUse, t.Open = Stopped, "", false, "" })
}

func (s *Session) open() error {
	rate, err := system.GraphRate()
	if err != nil {
		return err
	}
	if rate != s.opts.Rate {
		return fmt.Errorf("the filters are for %d Hz, the audio system runs at %d Hz", s.opts.Rate, rate)
	}
	if s.route, err = system.Prepare(s.opts.Output, rate, s.opts.AllowVirtual); err != nil {
		return err
	}
	if err := s.startEngine(); err != nil {
		return err
	}
	if err := s.route.Activate(s.opts.Auto); err != nil {
		return err
	}
	s.update(func(t *Status) { t.InUse, t.Output = true, s.route.Output })
	return nil
}

// startEngineOnce starts the engine and connects it. See startEngine.
func (s *Session) startEngineOnce() error {
	s.stopEngine()
	file := filepath.Join(s.route.Dir, "config.yml")
	if err := os.WriteFile(file, s.config, 0o600); err != nil {
		return err
	}
	var err error
	if s.proc, err = startProcess(s.opts.Engine, file); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exited := s.proc.exited
	go func() {
		select {
		case <-exited:
			cancel()
		case <-ctx.Done():
		}
	}()
	if s.client, err = engine.Dial(ctx, s.proc.port); err != nil {
		s.client = nil
		return errors.Join(err, s.proc.problem())
	}
	if err := s.close(); err != nil {
		return err
	}
	if err := s.route.Connect(s.opts.Buffer); err != nil {
		return err
	}
	if err := s.client.Confirm(s.config); err != nil {
		return err
	}
	path, err := s.client.Active()
	if err != nil {
		return err
	}
	if path != engine.Filtered {
		return fmt.Errorf("engine started with %s", path)
	}
	s.proc.clear() // messages from before the input was connected
	s.update(func(t *Status) { t.State, t.Path, t.Clipped, t.Dropouts = Running, path, 0, 0 })
	return nil
}

func (s *Session) stopEngine() {
	if s.client != nil {
		s.client.Close()
		s.client = nil
	}
	if s.proc != nil {
		s.proc.stop()
		s.proc = nil
	}
}

const (
	maxRestarts   = 3
	restartWindow = time.Minute
)

// recover starts the engine again after a problem. Players are silent
// meanwhile, and continue with the filters on. It returns the problem, and
// sets s.fatal if the engine does not stay up.
func (s *Session) recover(problem error) error {
	s.update(func(t *Status) { t.Path, t.Problem = "", problem.Error() })
	for {
		if err := s.lost(); err != nil {
			s.fatal = err
			return s.fatal
		}
		if ok, err := s.route.OutputPresent(); err == nil && !ok {
			s.stopEngine()
			s.update(func(t *Status) { t.State, t.VolumeProblem = Waiting, "" })
			return problem
		}
		s.restarts = slices.DeleteFunc(s.restarts, func(t time.Time) bool { return time.Since(t) > restartWindow })
		if len(s.restarts) == maxRestarts {
			s.fatal = fmt.Errorf("%w, %d times within a minute: %w", errFatal, maxRestarts+1, problem)
			return s.fatal
		}
		s.restarts = append(s.restarts, time.Now())
		s.update(func(t *Status) { t.Restarts++ })
		err := s.resume()
		if err == nil {
			return problem
		}
		problem = errors.Join(problem, err)
	}
}

// resume starts the engine again. The output may have been away meanwhile, and
// have another volume now.
func (s *Session) resume() error {
	s.stopEngine()
	if err := s.route.Returned(); err != nil {
		return err
	}
	return s.startEngine()
}

// lost waits until the audio system answers, and returns an error if it was
// restarted or is gone.
func (s *Session) lost() error {
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		lost, err := s.route.Lost()
		if err == nil && !lost {
			return nil
		}
		if err == nil || time.Now().After(end) {
			return fmt.Errorf("%w: %w", errFatal, ErrRouteLost)
		}
	}
}

// loop watches the engine and the route until Stop or a fatal problem.
func (s *Session) loop() error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	failures := 0
	events, stop := system.Events()
	defer func() { stop() }()
	for s.fatal == nil && s.quit == nil {
		var exited chan struct{}
		if s.proc != nil {
			exited = s.proc.exited
		}
		select {
		case f := <-s.work:
			f()
		case <-exited:
			_ = s.recover(s.proc.problem())
		case _, ok := <-events:
			if !ok {
				// The audio system went away, or only our listener.
				events = nil
				if err := s.lost(); err != nil {
					s.fatal = err
				}
				continue
			}
			if s.client == nil {
				continue // the output is away, see resume
			}
			if err := s.syncVolume(); err != nil {
				// Is the virtual sink gone? Then players are unfiltered now.
				if err := s.lost(); err != nil {
					s.fatal = err
				}
			}
		case <-tick.C:
			if events == nil {
				stop()
				events, stop = system.Events()
			}
			if s.client == nil {
				if ok, err := s.route.OutputPresent(); err == nil && ok {
					if err := s.resume(); err != nil {
						_ = s.recover(err)
					}
				}
				continue
			}
			// Twice in a row: one slow reply must not interrupt the sound.
			if err := s.check(); err == nil {
				failures = 0
			} else if failures++; failures > 1 {
				failures = 0
				_ = s.recover(err)
			}
		}
	}
	return s.fatal
}

// check compares what is running with what should be, and updates the status.
func (s *Session) check() error {
	path, err := s.client.Active()
	if err != nil {
		return err
	}
	if err := s.client.Confirm(s.config); err != nil {
		return err
	}
	clipped, err := s.client.Clipped()
	if err != nil {
		return err
	}
	sink, err := system.DefaultSink()
	if err != nil {
		return err
	}
	s.update(func(t *Status) {
		t.Path, t.Clipped, t.Dropouts, t.InUse = path, clipped, s.proc.dropouts(), sink == system.InputSink
	})
	if err := s.route.Check(); err != nil {
		return err
	}
	// No reason to start the engine again: it is the output that refuses.
	_ = s.syncVolume()
	return nil
}

// syncVolume copies the volume and mute, and shows a failure until it works:
// the user may think that the sound is off.
func (s *Session) syncVolume() error {
	err := s.route.SyncVolume()
	s.update(func(t *Status) {
		if t.VolumeProblem = ""; err != nil {
			t.VolumeProblem = err.Error()
		}
	})
	return err
}

// process is a running CamillaDSP.
type process struct {
	cmd    *exec.Cmd
	port   int
	exited chan struct{}
	err    error
	log    logTail
}

func startProcess(bin, config string) (*process, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &process{port: l.Addr().(*net.TCPAddr).Port, exited: make(chan struct{})}
	l.Close()
	// --mute2: both paths are open by default, which would be too loud.
	p.cmd = exec.Command(bin, "-a", "127.0.0.1", "-p", fmt.Sprint(p.port), "-l", "warn",
		"--gain", "0", "--gain1", "0", "--gain2", "0", "--mute2", config)
	p.cmd.Stdout, p.cmd.Stderr = &p.log, &p.log
	// Own process group: Ctrl-C must reach us first, so players are moved
	// before the engine stops. Pdeathsig stops the engine if we are killed.
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { p.err = p.cmd.Wait(); close(p.exited) }()
	return p, nil
}

func (p *process) stop() {
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.exited:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
}

func (p *process) clear()        { p.log.clear() }
func (p *process) dropouts() int { return p.log.count() }

// problem describes why the process ended, or is nil while it runs.
func (p *process) problem() error {
	select {
	case <-p.exited:
		return fmt.Errorf("CamillaDSP stopped (%v)\n%s", p.err, p.log.String())
	default:
		return nil
	}
}

// logTail counts dropout messages and keeps the last lines.
type logTail struct {
	mu       sync.Mutex
	partial  []byte
	lines    []string
	dropouts int
}

func (l *logTail) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.partial = append(l.partial, b...)
	for {
		i := bytes.IndexByte(l.partial, '\n')
		if i < 0 {
			break
		}
		line := string(l.partial[:i])
		l.partial = l.partial[i+1:]
		if strings.Contains(line, "buffer empty") || strings.Contains(line, "dropping") {
			l.dropouts++
		}
		if l.lines = append(l.lines, line); len(l.lines) > 20 {
			l.lines = l.lines[1:]
		}
	}
	if len(l.partial) > 64<<10 {
		l.partial = nil
	}
	return len(b), nil
}

func (l *logTail) count() int { l.mu.Lock(); defer l.mu.Unlock(); return l.dropouts }
func (l *logTail) clear()     { l.mu.Lock(); defer l.mu.Unlock(); l.dropouts = 0 }
func (l *logTail) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}
