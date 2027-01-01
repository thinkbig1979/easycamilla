// Package engine talks to CamillaDSP over its WebSocket.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"easycamilla/internal/generator"
)

type Client struct {
	mu   sync.Mutex
	conn *websocket.Conn
	// LocalPort is the port of our side of the connection.
	LocalPort int
}

// Dial retries until the engine accepts the connection or ctx ends.
func Dial(ctx context.Context, port int) (*Client, error) {
	local := 0
	direct := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := new(net.Dialer).DialContext(ctx, network, address)
		if err == nil {
			local = c.LocalAddr().(*net.TCPAddr).Port
		}
		return c, err
	}}}
	for {
		conn, _, err := websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d", port), &websocket.DialOptions{HTTPClient: direct})
		if err == nil {
			conn.SetReadLimit(16 << 20)
			return &Client{conn: conn, LocalPort: local}, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no connection to CamillaDSP: %w", err)
		case <-time.After(5 * time.Millisecond): // short: until then, others can connect
		}
	}
}

func (c *Client) Close() { c.conn.CloseNow() }

// call sends a command and decodes its value into out, which may be nil.
func (c *Client) call(name string, arg, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var msg any = name
	if arg != nil {
		msg = map[string]any{name: arg}
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	_, b, err = c.conn.Read(ctx)
	if err != nil {
		return err
	}
	var reply map[string]struct {
		Result json.RawMessage `json:"result"`
		Value  json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(b, &reply); err != nil {
		return fmt.Errorf("%s: unexpected reply %s", name, b)
	}
	r, ok := reply[name]
	if !ok || string(r.Result) != `"Ok"` {
		return fmt.Errorf("%s failed: %s", name, b)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Value, out)
}

func (c *Client) Clipped() (n int, err error) { err = c.call("GetClippedSamples", nil, &n); return }

type Path string

const (
	Filtered Path = "FILTERS ON"
	Bypassed Path = "BYPASSED"
)

// Active reads from the engine which path is open.
func (c *Client) Active() (Path, error) {
	var faders []struct {
		Volume float64 `json:"volume"`
		Mute   bool    `json:"mute"`
	}
	if err := c.call("GetFaders", nil, &faders); err != nil {
		return "", err
	}
	if len(faders) < 3 {
		return "", fmt.Errorf("engine reports %d faders, expected 5", len(faders))
	}
	if m := faders[0]; m.Volume != 0 || m.Mute {
		return "", fmt.Errorf("the main volume of CamillaDSP was changed by another program")
	}
	f, b := faders[generator.FaderFiltered], faders[generator.FaderBypass]
	if f.Volume != 0 || b.Volume != 0 {
		return "", fmt.Errorf("fader levels were changed: Aux1 %.1f dB, Aux2 %.1f dB", f.Volume, b.Volume)
	}
	switch {
	case !f.Mute && b.Mute:
		return Filtered, nil
	case f.Mute && !b.Mute:
		return Bypassed, nil
	case f.Mute:
		return "", fmt.Errorf("both paths are muted")
	}
	// Both open adds the paths together and is too loud.
	_ = c.mute(generator.FaderBypass, true)
	return "", fmt.Errorf("both paths were open, bypass has been muted")
}

func (c *Client) mute(fader int, on bool) error {
	return c.call("SetFaderMute", []any{fader, on}, nil)
}

// Switch opens one path and confirms it with the engine. It mutes first, so a
// failure halfway gives silence and not a jump in level.
func (c *Client) Switch(to Path) error {
	open, shut := generator.FaderFiltered, generator.FaderBypass
	if to == Bypassed {
		open, shut = shut, open
	}
	if err := c.mute(shut, true); err != nil {
		return err
	}
	if err := c.mute(open, false); err != nil {
		return err
	}
	got, err := c.Active()
	if err == nil && got != to {
		err = fmt.Errorf("engine reports %s after switching to %s", got, to)
	}
	return err
}

// Confirm checks that the running configuration holds everything that was
// sent. Values that the engine filled in by itself are ignored.
func (c *Client) Confirm(config []byte) error {
	var text string
	if err := c.call("GetConfigJson", nil, &text); err != nil {
		return err
	}
	var got, want any
	if err := errors.Join(json.Unmarshal([]byte(text), &got), json.Unmarshal(config, &want)); err != nil {
		return err
	}
	if where := missing(got, want, ""); where != "" {
		return fmt.Errorf("the running configuration differs at %s", where)
	}
	return nil
}

// missing returns the first place where got does not hold want.
func missing(got, want any, path string) string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return path
		}
		for k, v := range w {
			if p := missing(g[k], v, path+"/"+k); p != "" {
				return p
			}
		}
		// An extra filter or mixer is harmless, an extra pipeline step is
		// found by the length check below.
		return ""
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return path
		}
		for i := range w {
			if p := missing(g[i], w[i], fmt.Sprintf("%s/%d", path, i)); p != "" {
				return p
			}
		}
		return ""
	case float64:
		// The engine stores some values in 32 bits.
		if g, ok := got.(float64); ok && math.Abs(g-w) <= 1e-6*max(1, math.Abs(w)) {
			return ""
		}
		return path
	}
	if got != want {
		return path
	}
	return ""
}

// set sends a configuration and waits until it is active.
func (c *Client) set(config []byte) error {
	if err := c.call("SetConfig", string(config), nil); err != nil {
		return err
	}
	// The reply comes before the change is active.
	var err error
	for range 40 {
		if err = c.Confirm(config); err == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

// ErrSilent means that the engine could not be brought back to a known state.
// Its output is muted.
var ErrSilent = errors.New("the previous filters could not be restored, sound is muted")

// Replace changes the configuration behind a short fade, and opens the given
// path. If that fails it returns to the old configuration, filters on.
func (c *Client) Replace(old, config []byte, path Path) error {
	if err := c.call("ValidateConfig", string(config), nil); err != nil {
		return fmt.Errorf("CamillaDSP rejects the configuration: %w", err)
	}
	fade := time.Duration(generator.MainRampMs*1.5) * time.Millisecond
	if err := c.mute(0, true); err != nil {
		return err
	}
	time.Sleep(fade)
	activate := func(config []byte, want Path) error {
		open, shut := generator.FaderFiltered, generator.FaderBypass
		if want == Bypassed {
			open, shut = shut, open
		}
		if err := c.set(config); err != nil {
			return err
		}
		if err := c.mute(shut, true); err != nil {
			return err
		}
		if err := c.mute(open, false); err != nil {
			return err
		}
		if err := c.mute(0, false); err != nil {
			return err
		}
		if path, err := c.Active(); err != nil {
			return errors.Join(err, c.mute(0, true))
		} else if path != want {
			return errors.Join(fmt.Errorf("engine reports %s", path), c.mute(0, true))
		}
		return nil
	}
	err := activate(config, path)
	if err == nil {
		return nil
	}
	if back := activate(old, Filtered); back != nil {
		_ = c.mute(0, true)
		return errors.Join(err, back, ErrSilent)
	}
	return fmt.Errorf("the previous filters are active again: %w", err)
}
