package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

type fader struct {
	Volume float64 `json:"volume"`
	Mute   bool    `json:"mute"`
}

// fake is a CamillaDSP that holds faders. failAt makes the nth mute command fail.
type fake struct {
	faders [5]fader
	log    [][2]any
	failAt int
	// For Replace: the running configuration, and how SetConfig misbehaves.
	config string
	reject string // ValidateConfig refuses this one
	ignore string // SetConfig says Ok, but nothing changes
	broken string // SetConfig fails for this one
	loud   bool   // the configuration changed while main was not muted
}

func (f *fake) dial(t *testing.T) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		for {
			_, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			reply := map[string]any{"GetFaders": map[string]any{"result": "Ok", "value": f.faders}}
			var m map[string][2]any
			var text map[string]string
			if string(b) == `"GetConfigJson"` {
				reply = map[string]any{"GetConfigJson": map[string]any{"result": "Ok", "value": f.config}}
			} else if json.Unmarshal(b, &text) == nil && len(text) == 1 {
				for name, c := range text {
					var result any = "Ok"
					switch {
					case name == "ValidateConfig" && c == f.reject, name == "SetConfig" && c == f.broken:
						result = map[string]string{"ConfigValidationError": "no"}
					case name == "SetConfig" && c != f.ignore:
						f.config, f.loud = c, f.loud || !f.faders[0].Mute
					}
					reply = map[string]any{name: map[string]any{"result": result}}
				}
			} else if json.Unmarshal(b, &m) == nil {
				a := m["SetFaderMute"]
				f.log = append(f.log, a)
				var result any = "Ok"
				if len(f.log) == f.failAt {
					result = map[string]string{"InvalidFaderError": "no"}
				} else {
					f.faders[int(a[0].(float64))].Mute = a[1].(bool)
				}
				reply = map[string]any{"SetFaderMute": map[string]any{"result": result}}
			}
			out, _ := json.Marshal(reply)
			if c.Write(r.Context(), websocket.MessageText, out) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	c, err := Dial(context.Background(), srv.Listener.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestSwitchMutesFirst(t *testing.T) {
	f := &fake{}
	f.faders[2].Mute = true
	c := f.dial(t)
	if err := c.Switch(Bypassed); err != nil {
		t.Fatal(err)
	}
	if err := c.Switch(Filtered); err != nil {
		t.Fatal(err)
	}
	want := [][2]any{{1., true}, {2., false}, {2., true}, {1., false}}
	if !reflect.DeepEqual(f.log, want) {
		t.Errorf("commands %v, want %v", f.log, want)
	}
}

func TestSwitchFailsToSilence(t *testing.T) {
	f := &fake{failAt: 2}
	f.faders[2].Mute = true
	if err := f.dial(t).Switch(Bypassed); err == nil {
		t.Fatal("no error")
	}
	if !f.faders[1].Mute || !f.faders[2].Mute {
		t.Errorf("a path is open after a failed switch: %v", f.faders)
	}
}

func TestActive(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*[5]fader)
		want string
	}{
		"both open":      {func(f *[5]fader) {}, "both paths were open"},
		"both muted":     {func(f *[5]fader) { f[1].Mute, f[2].Mute = true, true }, "both paths are muted"},
		"aux level":      {func(f *[5]fader) { f[2].Mute = true; f[1].Volume = -3 }, "fader levels"},
		"main volume up": {func(f *[5]fader) { f[2].Mute = true; f[0].Volume = 20 }, "main volume"},
	} {
		f := &fake{}
		c.set(&f.faders)
		if _, err := f.dial(t).Active(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		}
		if name == "both open" && !f.faders[2].Mute {
			t.Error("bypass was not muted")
		}
	}
}

func TestReplace(t *testing.T) {
	const old, next = `{"a":[1,2]}`, `{"a":[1,3]}`
	for name, c := range map[string]struct {
		f          fake
		err        string
		config     string
		mainMuted  bool
		wantSilent bool
		path       Path
	}{
		"ok":                     {fake{}, "", next, false, false, Filtered},
		"stays bypassed":         {fake{}, "", next, false, false, Bypassed},
		"rejected":               {fake{reject: next}, "rejects", old, false, false, Filtered},
		"not applied":            {fake{ignore: next}, "previous filters are active", old, false, false, Filtered},
		"fails":                  {fake{broken: next}, "previous filters are active", old, false, false, Filtered},
		"no way back is silence": {fake{broken: old, ignore: next, config: `{}`}, "muted", `{}`, true, true, Filtered},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := c.f
			if f.config == "" {
				f.config = old
			}
			f.faders[1].Mute = true // bypassed before the change
			err := f.dial(t).Replace([]byte(old), []byte(next), c.path)
			if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
				t.Fatalf("got %v, want %q", err, c.err)
			}
			if errors.Is(err, ErrSilent) != c.wantSilent || f.config != c.config || f.faders[0].Mute != c.mainMuted || f.loud {
				t.Errorf("config %s, faders %v, changed while audible: %v, %v", f.config, f.faders, f.loud, err)
			}
			if name == "ok" && (f.faders[1].Mute || !f.faders[2].Mute) || name == "stays bypassed" && (!f.faders[1].Mute || f.faders[2].Mute) {
				t.Error("the wrong path is open after a change")
			}
		})
	}
}

func TestConfirmFindsDifferences(t *testing.T) {
	c := (&fake{config: `{"a":{"x":0.1000000015,"extra":null},"p":[{"bypassed":true}]}`}).dial(t)
	for config, ok := range map[string]bool{
		`{"a":{"x":0.1}}`: true, `{"a":{"x":0.2}}`: false, `{"b":1}`: false, `{"p":[{"bypassed":false}]}`: false, `{"p":[]}`: false,
	} {
		if err := c.Confirm([]byte(config)); (err == nil) != ok {
			t.Errorf("%s: %v", config, err)
		}
	}
}
