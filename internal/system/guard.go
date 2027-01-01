package system

import (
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
		for {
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
			select { // the audio system is not there yet
			case <-g.quit:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	return g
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
