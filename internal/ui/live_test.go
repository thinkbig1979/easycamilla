//go:build live

package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bankai-tensei/gowaku/gowakutest"
	"github.com/bankai-tensei/gowaku/input"

	"easycamilla/internal/client"
	"easycamilla/internal/engine"
	"easycamilla/internal/session"
)

// TestLive drives the window with the real core. scripts/live_test.py window
// runs it, with virtual outputs and its own settings.
func TestLive(t *testing.T) {
	c, err := client.New()
	if err != nil {
		t.Fatal(err)
	}
	tt := gowakutest.New(t, App{Backend: c, Sync: true}, gowakutest.Options{Width: 680, Height: 640, Scale: 2})
	tt.Advance(time.Second)
	is := func(what string, state session.State, path engine.Path) {
		t.Helper()
		tt.Advance(time.Second)
		if s, err := c.Status(); err != nil || s.State != state || s.Path != path {
			t.Fatalf("%s: %+v, %v\n%s", what, s, err, tt.Dump())
		}
	}
	tt.DropFiles("Library", os.Getenv("EXPORT"))
	tt.Advance(time.Second)
	shot(tt, "import")
	tap(tt, "Import and apply")
	is("import and apply", session.Running, engine.Filtered)
	tt.Key(input.KeySpace, 0)
	is("space", session.Running, engine.Bypassed)
	shot(tt, "connected")
	tap(tt, "Filters on")
	is("click", session.Running, engine.Filtered)
	tap(tt, "Turn off")
	is("question", session.Running, engine.Filtered)
	if !strings.Contains(tt.Dump(), "10 dB louder") {
		t.Error("no warning")
	}
	tap(tt, "Continue")
	is("off", session.Stopped, "")
	tap(tt, "Turn on")
	is("on", session.Running, engine.Filtered)
}
