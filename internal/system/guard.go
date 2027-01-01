package system

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"time"
)

// active is set while players are on our virtual sink. It changes only inside
// ours, so that the guard never mutes an output that Activate just released.
var active atomic.Bool

// Guard waits for outputs that appear after a restart of PipeWire, while the
// filters are not back yet.
type Guard struct{ quit, done chan struct{} }

// StartGuard mutes each default output as soon as it appears, until Stop.
// Once per device: an unmute by the user holds.
func StartGuard() *Guard {
	g := &Guard{make(chan struct{}), make(chan struct{})}
	go func() {
		defer close(g.done)
		runtime.LockOSThread() // for Events
		defer runtime.UnlockOSThread()
		seen := map[int]bool{} // by index, which a device gets anew when it returns
		pause := shortPause
		for {
			started := time.Now()
			events, stop := Events()
			guardDefault(seen)
			for open := true; open; {
				select {
				case <-g.quit:
					stop()
					return
				case _, open = <-events:
					guardDefault(seen)
				}
			}
			stop()
			// The audio system is not there. Commands cost much, so ask less and
			// less, but at once when its socket answers again.
			if pause = min(2*pause, longPause); time.Since(started) > longPause {
				pause = shortPause
			}
			gone := !answers()
			for end := time.Now().Add(pause); time.Now().Before(end); {
				select {
				case <-g.quit:
					return
				case <-time.After(shortPause):
				}
				if now := answers(); gone && now {
					pause = shortPause
					break
				} else {
					gone = gone || !now
				}
			}
		}
	}()
	return g
}

const shortPause, longPause = 50 * time.Millisecond, time.Second

// answers reports whether somebody listens on the socket of pactl.
func answers() bool {
	c, err := net.DialTimeout("unix", filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "pulse", "native"), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func (g *Guard) Stop() { close(g.quit); <-g.done }

func guardDefault(seen map[int]bool) {
	dir, err := StateDir()
	if err != nil {
		return
	}
	// Both at once, and no more questions than needed: this can be heard.
	var all map[string]sink
	listed := make(chan error, 1)
	go func() {
		var err error
		all, err = sinks()
		listed <- err
	}()
	name, err := DefaultSink()
	if err := <-listed; err != nil {
		return
	}
	s, ok := all[name]
	if err != nil || name == InputSink || !ok || seen[s.index] {
		return
	}
	if ours(dir, func(names []string) ([]string, error) {
		if active.Load() || s.mute {
			return names, nil
		}
		mute := func() error { return setMute(name, true) }
		if s.asleep {
			err = awake(name, mute)
		} else {
			err = mute()
		}
		if err != nil {
			return names, err
		}
		return append(names, name), nil
	}) == nil {
		seen[s.index] = true
	}
}

// Elsewhere is the output that players use now, if that is not our virtual one.
func Elsewhere() (name string, muted, byUs bool) {
	now, err := DefaultSink()
	if err != nil || now == InputSink {
		return "", false, false
	}
	all, err := sinks()
	s, ok := all[now]
	if err != nil || !ok {
		return "", false, false
	}
	if dir, err := StateDir(); err == nil && s.mute {
		byUs = slices.Contains(mutedByUs(dir), now)
	}
	return label(all, now, s), s.mute, byUs
}

// Silence is a reason for no sound while the filters are off.
type Silence struct {
	// Stuck: players are on our virtual sink, and nothing plays it.
	Stuck bool
	// Muted is the name for people of an output that we muted for safety.
	Muted string
}

// FindSilence looks for a reason that the user cannot know.
func FindSilence() (s Silence, err error) {
	dir, err := StateDir()
	if err != nil {
		return s, err
	}
	names := mutedByUs(dir)
	all, err := sinks()
	if err != nil {
		return s, err
	}
	now, err := DefaultSink()
	if err != nil {
		return s, err
	}
	_, exists := all[InputSink]
	s.Stuck = exists && now == InputSink
	if slices.Contains(names, now) {
		names = []string{now}
	}
	for _, n := range names {
		if info, ok := all[n]; ok {
			s.Muted = label(all, n, info)
		}
	}
	return s, nil
}
