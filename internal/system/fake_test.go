package system

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The tests never reach the audio system of this computer: PATH holds only
// links to this test program, which then plays pactl, pw-link and pacat on a
// sound system that is a JSON file.

type fakeSink struct {
	Index   int
	Volume  []int
	Mute    bool
	Virtual bool   // not a real device
	Map     string // channel map, default front-left,front-right
	Stuck   bool   // refuses a new volume or mute
	Step    int    // rounds the volume down to a multiple of this
}

type fakeAudio struct {
	Default string
	Next    int
	Sinks   map[string]*fakeSink
	Noise   string // on stderr of every listing
	Log     []string
}

func TestMain(m *testing.M) {
	if name := filepath.Base(os.Args[0]); slices.Contains([]string{"pactl", "pw-link", "pacat"}, name) {
		os.Exit(fakeCommand(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// change reads and writes the state while no other command does.
func change(file string, f func(*fakeAudio)) {
	l, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		panic(err)
	}
	var a fakeAudio
	if b, _ := os.ReadFile(file); len(b) > 0 {
		if err := json.Unmarshal(b, &a); err != nil {
			panic(err)
		}
	}
	f(&a)
	b, _ := json.Marshal(a)
	_ = l.Truncate(0)
	_, _ = l.WriteAt(b, 0)
}

func fakeCommand(name string, args []string) (code int) {
	if name == "pacat" {
		return 0
	}
	fail := func(s string) { fmt.Fprintln(os.Stderr, s); code = 1 }
	change(os.Getenv("FAKE_AUDIO"), func(a *fakeAudio) {
		line := strings.Join(append([]string{name}, args...), " ")
		names := []string{}
		for n := range a.Sinks {
			names = append(names, n)
		}
		slices.Sort(names)
		one := func(n string) *fakeSink {
			if a.Sinks[n] == nil {
				fail("Failure: No such entity")
			}
			return a.Sinks[n]
		}
		if strings.Contains(line, "set-") || strings.Contains(line, "load-") {
			a.Log = append(a.Log, line)
		}
		switch {
		case name == "pw-link" && args[0] == "-i":
			for _, n := range names {
				fmt.Printf("%s:playback_FL\n%[1]s:playback_FR\n", n)
			}
		case name == "pw-link":
			fail("failed to link ports: File exists")
		case line == "pactl get-default-sink":
			fmt.Println(a.Default)
		case args[0] == "set-default-sink":
			a.Default = args[1]
		case line == "pactl --format=json list sinks":
			var list []map[string]any
			for _, n := range names {
				s, flags := a.Sinks[n], []string{"HARDWARE"}
				if s.Virtual {
					flags = nil
				}
				list = append(list, map[string]any{"index": s.Index, "name": n, "mute": s.Mute, "flags": flags, "channel_map": s.Map})
			}
			fmt.Fprint(os.Stderr, a.Noise)
			_ = json.NewEncoder(os.Stdout).Encode(list)
		case line == "pactl list short sinks":
			for _, n := range names {
				fmt.Printf("%d\t%s\tPipeWire\tfloat32le 2ch 48000Hz\tIDLE\n", a.Sinks[n].Index, n)
			}
		case line == "pactl list short modules":
			if a.Sinks[InputSink] != nil {
				fmt.Printf("7\tmodule-null-sink\tsink_name=%s rate=48000\n", InputSink)
			}
		case args[0] == "load-module":
			a.add(InputSink, 100, false)
		case args[0] == "unload-module":
			delete(a.Sinks, InputSink)
		case args[0] == "get-sink-mute":
			if s := one(args[1]); s != nil {
				fmt.Println("Mute:", map[bool]string{true: "yes", false: "no"}[s.Mute])
			}
		case args[0] == "set-sink-mute":
			if s := one(args[1]); s != nil && !s.Stuck {
				s.Mute = args[2] == "1"
			}
		case args[0] == "get-sink-volume":
			if s := one(args[1]); s != nil {
				for i, v := range s.Volume {
					fmt.Printf("channel%d: %d / %d%% / 0 dB,   ", i, v, v*100/65536)
				}
			}
		case args[0] == "set-sink-volume":
			if s := one(args[1]); s != nil && !s.Stuck {
				for i := range s.Volume {
					v, _ := strconv.Atoi(args[min(2+i, len(args)-1)])
					if s.Step > 0 {
						v -= v % s.Step
					}
					s.Volume[i] = v
				}
			}
		default:
			fail("not in the fake: " + line)
		}
	})
	return code
}

func (a *fakeAudio) add(name string, percent int, mute bool) *fakeSink {
	a.Next++
	s := &fakeSink{Index: a.Next, Volume: []int{percent * 65536 / 100, percent * 65536 / 100}, Mute: mute, Map: "front-left,front-right"}
	if a.Sinks == nil {
		a.Sinks = map[string]*fakeSink{}
	}
	a.Sinks[name] = s
	return s
}

// audio is the fake sound system of one test.
type audio struct {
	t    *testing.T
	file string
}

func newAudio(t *testing.T) audio {
	t.Helper()
	dir, self := t.TempDir(), must(os.Executable())
	for _, n := range []string{"pactl", "pw-link", "pacat"} {
		if err := os.Symlink(self, filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	a := audio{t, filepath.Join(dir, "audio.json")}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_AUDIO", a.file)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return a
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func (a audio) change(f func(*fakeAudio)) { change(a.file, f) }

// sink adds a device. The first one is the default.
func (a audio) sink(name string, percent int, mute bool) {
	a.change(func(f *fakeAudio) {
		if f.add(name, percent, mute); f.Default == "" {
			f.Default = name
		}
	})
}

func (a audio) set(name string, percent int, mute bool) {
	a.change(func(f *fakeAudio) {
		s := f.Sinks[name]
		s.Volume, s.Mute = []int{percent * 65536 / 100, percent * 65536 / 100}, mute
	})
}

// expect compares the sinks with texts such as "speaker 50%" or "dac 30% muted".
func (a audio) expect(when string, want ...string) {
	a.t.Helper()
	a.change(func(f *fakeAudio) {
		for _, w := range want {
			name, _, _ := strings.Cut(w, " ")
			got := name + " gone"
			if s := f.Sinks[name]; s != nil {
				got = fmt.Sprintf("%s %d%%", name, (slices.Max(s.Volume)*100+32768)/65536)
				if s.Mute {
					got += " muted"
				}
			}
			if got != w {
				a.t.Errorf("%s: got %q, want %q", when, got, w)
			}
		}
	})
}

func (a audio) expectDefault(when, want string) {
	a.t.Helper()
	a.change(func(f *fakeAudio) {
		if f.Default != want {
			a.t.Errorf("%s: players are on %s, want %s", when, f.Default, want)
		}
	})
}

// route starts the filters, without an engine.
func (a audio) route(output string, auto bool) *Route {
	a.t.Helper()
	r, err := Prepare(output, 48000, false)
	if err == nil {
		err = r.Activate(auto)
	}
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { r.lock.Close() })
	return r
}

func (a audio) ok(err error) {
	a.t.Helper()
	if err != nil {
		a.t.Fatal(err)
	}
}
