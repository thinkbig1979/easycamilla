// Package fakeaudio is a sound system for tests that is a JSON file. The tests
// never reach the audio system of this computer: PATH holds only links to the
// test program, which then plays pactl, pw-link and pacat.
package fakeaudio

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

const virtual = "easycamilla_input"

// Sink is an output device.
type Sink struct {
	Index       int
	Volume      []int
	Mute        bool
	Virtual     bool // not a real device
	Description string
	Map         string // channel map, default front-left,front-right
	Stuck       bool   // refuses a new volume or mute
	Once        bool   // its volume does not change what its monitor gives
	Step        int    // rounds the volume down to a multiple of this
}

// Stream is a player.
type Stream struct {
	Sink   string
	Corked bool // paused
	App    string
}

// State is everything the fake knows.
type State struct {
	Default string
	Next    int
	Sinks   map[string]*Sink
	Noise   string // on stderr of every listing
	Log     []string
	Streams []Stream
	Away    bool // no command gets an answer
	Calls   int  // commands that were run
	Twice   bool // a new virtual sink applies its volume too, whatever we ask
	Rate    int  // the sample rate, zero: pw-metadata fails
}

var commands = []string{"pactl", "pw-link", "pacat", "pw-metadata"}

// Main is the TestMain of a package that uses this.
func Main(m *testing.M) {
	if name := filepath.Base(os.Args[0]); slices.Contains(commands, name) {
		os.Exit(fakeCommand(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// change reads and writes the state while no other command does.
func change(file string, f func(*State)) {
	l, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		panic(err)
	}
	var a State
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
	change(os.Getenv("FAKE_AUDIO"), func(a *State) {
		line := strings.Join(append([]string{name}, args...), " ")
		if a.Calls++; a.Away {
			fail("Connection failure: Connection refused")
			return
		}
		names := []string{}
		for n := range a.Sinks {
			names = append(names, n)
		}
		slices.Sort(names)
		one := func(n string) *Sink {
			if a.Sinks[n] == nil {
				fail("Failure: No such entity")
			}
			return a.Sinks[n]
		}
		if strings.Contains(line, "set-") || strings.Contains(line, "load-") {
			a.Log = append(a.Log, line)
		}
		switch {
		case name == "pw-metadata" && a.Rate != 0:
			fmt.Printf("update: id:0 key:'clock.rate' value:'%d' type:''\n", a.Rate)
		case name == "pw-metadata":
			fail("not in the fake: " + line)
		case name == "pw-link" && args[0] == "-i":
			for _, n := range names {
				fmt.Printf("%s:playback_FL\n%[1]s:playback_FR\n", n)
			}
		case name == "pw-link":
			fail("failed to link ports: File exists")
		case line == "pactl info":
			fmt.Println("Server Name: PulseAudio (on PipeWire 1.4.2)")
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
				volume := map[string]any{}
				for i, c := range strings.Split(s.Map, ",") {
					if i < len(s.Volume) {
						volume[c] = map[string]any{"value": s.Volume[i]}
					}
				}
				list = append(list, map[string]any{"index": s.Index, "name": n, "mute": s.Mute, "flags": flags, "channel_map": s.Map, "description": s.Description, "volume": volume,
					"properties": map[string]string{"monitor.channel-volumes": strconv.FormatBool(!s.Once)}})
			}
			fmt.Fprint(os.Stderr, a.Noise)
			_ = json.NewEncoder(os.Stdout).Encode(list)
		case line == "pactl --format=json list sink-inputs":
			list := []map[string]any{}
			for _, s := range a.Streams {
				list = append(list, map[string]any{"sink": a.Sinks[s.Sink].Index, "corked": s.Corked, "properties": map[string]string{"application.name": s.App}})
			}
			_ = json.NewEncoder(os.Stdout).Encode(list)
		case line == "pactl list short sinks":
			for _, n := range names {
				fmt.Printf("%d\t%s\tPipeWire\tfloat32le 2ch 48000Hz\tIDLE\n", a.Sinks[n].Index, n)
			}
		case line == "pactl list short modules":
			if a.Sinks[virtual] != nil {
				fmt.Printf("7\tmodule-null-sink\tsink_name=%s rate=48000\n", virtual)
			}
		case args[0] == "load-module":
			a.Add(virtual, 100, false).Once = strings.Contains(line, "monitor.channel-volumes=false") && !a.Twice
		case args[0] == "unload-module":
			delete(a.Sinks, virtual)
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

func (a *State) Add(name string, percent int, mute bool) *Sink {
	a.Next++
	s := &Sink{Index: a.Next, Volume: []int{percent * 65536 / 100, percent * 65536 / 100}, Mute: mute, Map: "front-left,front-right"}
	if a.Sinks == nil {
		a.Sinks = map[string]*Sink{}
	}
	a.Sinks[name] = s
	return s
}

// Audio is the fake sound system of one test.
type Audio struct {
	t    *testing.T
	file string
}

func New(t *testing.T) Audio {
	t.Helper()
	dir, self := t.TempDir(), must(os.Executable())
	for _, n := range commands {
		if err := os.Symlink(self, filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	a := Audio{t, filepath.Join(dir, "audio.json")}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_AUDIO", a.file)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("PULSE_SERVER", "")
	return a
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func (a Audio) Change(f func(*State)) { change(a.file, f) }

// sink adds a device. The first one is the default.
func (a Audio) Sink(name string, percent int, mute bool) {
	a.Change(func(f *State) {
		if f.Add(name, percent, mute); f.Default == "" {
			f.Default = name
		}
	})
}

func (a Audio) Set(name string, percent int, mute bool) {
	a.Change(func(f *State) {
		s := f.Sinks[name]
		s.Volume, s.Mute = []int{percent * 65536 / 100, percent * 65536 / 100}, mute
	})
}

// expect compares the sinks with texts such as "speaker 50%" or "dac 30% muted".
func (a Audio) Expect(when string, want ...string) {
	a.t.Helper()
	a.Change(func(f *State) {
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

func (a Audio) ExpectDefault(when, want string) {
	a.t.Helper()
	a.Change(func(f *State) {
		if f.Default != want {
			a.t.Errorf("%s: players are on %s, want %s", when, f.Default, want)
		}
	})
}
