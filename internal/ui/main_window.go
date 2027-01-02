// Package ui is the window. It holds no logic of its own: it shows a State and
// passes what the user does to the Actions.
package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/bankai-tensei/gowaku"
	"github.com/bankai-tensei/gowaku/geom"
	"github.com/bankai-tensei/gowaku/input"
	"github.com/bankai-tensei/gowaku/layout"
	"github.com/bankai-tensei/gowaku/paint"
	"github.com/bankai-tensei/gowaku/semantics"
	"github.com/bankai-tensei/gowaku/text"
	"github.com/bankai-tensei/gowaku/theme"
	"github.com/bankai-tensei/gowaku/widgets/basic"
	"github.com/bankai-tensei/gowaku/widgets/control"
	"github.com/bankai-tensei/gowaku/widgets/interact"
	"github.com/bankai-tensei/gowaku/widgets/overlay"

	"easycamilla/internal/daemon"
	"easycamilla/internal/engine"
	"easycamilla/internal/importer"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
)

// State is everything the window shows.
type State struct {
	Status  daemon.Status
	Library []library.Entry
	Outputs []system.Output
	Now     time.Time
	Loaded  bool   // false until the first answer
	Busy    string // what is being done, empty: nothing
	// Findings of the check of this computer.
	Findings []system.Finding
}

// Actions are what the user can do. A nil action disables its control.
type Actions struct {
	Switch  func(engine.Path)
	Match   func(on bool)
	Apply   func(id string)
	More    func(ctx gowaku.BuildContext, id string)
	Import  func(paths []string) // nil paths: ask for a file
	Off     func()
	Start   func() // the last profile
	Undo    func()
	Setup   func()
	Output  func() // choose a device, and test it
	Restore func() // the normal sound, after a crash
	Close   func() // the window; the filters stay on
}

// Main is the main window.
type Main struct {
	gowaku.StatelessBase
	State   State
	Actions Actions
}

func (m Main) on() bool { return m.State.Status.State == session.Running }

// clicked runs f, and releases the keyboard after a mouse click. Otherwise the
// button would keep it, and Space would press it again instead of switching.
// With Tab, the button keeps the keyboard and shows it.
func clicked(ctx gowaku.BuildContext, f func()) func() {
	if f == nil {
		return nil
	}
	return func() {
		if ro, ok := ctx.RenderObject().(interface {
			FocusVisible() bool
			ClearFocus()
		}); ok && !ro.FocusVisible() {
			ro.ClearFocus()
		}
		f()
	}
}

func (m Main) Build(ctx gowaku.BuildContext) gowaku.Widget {
	th := basic.ThemeOf(ctx)
	page := basic.Pad(theme.Space24, basic.Column{Spacing: theme.Space20, Cross: layout.CrossStretch, Children: []gowaku.Widget{
		m.header(ctx, th),
		m.notice(),
		m.mainSwitch(ctx, th),
		m.levels(ctx, th),
		basic.Expanded{Child: m.library(ctx, th)},
		m.footer(ctx, th),
	}})
	var drop func(input.DragData, geom.Offset)
	if m.Actions.Import != nil {
		drop = func(d input.DragData, _ geom.Offset) { m.Actions.Import(d.Files) }
	}
	return interact.Actions{
		Actions: m.shortcuts(ctx),
		Child:   interact.DragTarget{Kinds: input.DataFiles, OnDrop: drop, Child: page},
	}
}

// shortcuts are the commands with a key. The footer and the help show the same list.
func (m Main) shortcuts(ctx gowaku.BuildContext) []interact.Action {
	ctrl := func(k input.KeyCode) interact.Shortcut {
		return interact.Shortcut{Key: k, Modifiers: input.ModControl}
	}
	to := func(p engine.Path) func() {
		if m.toggle() == nil {
			return nil
		}
		return func() { m.Actions.Switch(p) }
	}
	running := func(f func()) func() {
		if m.State.Status.State == session.Stopped || m.State.Status.State == "" {
			return nil
		}
		return f
	}
	var undo func()
	if m.State.Status.Previous != nil {
		undo = m.Actions.Undo
	}
	return []interact.Action{
		{Label: "Switch between filters and bypass", Shortcut: interact.Shortcut{Key: input.KeySpace}, OnInvoke: m.toggle()},
		{Label: "Filters on", Shortcut: interact.Shortcut{Key: input.KeyF}, OnInvoke: to(engine.Filtered)},
		{Label: "Bypass", Shortcut: interact.Shortcut{Key: input.KeyB}, OnInvoke: to(engine.Bypassed)},
		{Label: "Go back to the previous profile", Shortcut: ctrl(input.KeyZ), OnInvoke: undo},
		{Label: "Import a correction", Shortcut: ctrl(input.KeyO), OnInvoke: m.pick()},
		{Label: "Choose and test the output", Shortcut: ctrl(input.KeyP), OnInvoke: m.Actions.Output},
		{Label: "Turn the filters off", Shortcut: ctrl(input.KeyT), OnInvoke: running(m.Actions.Off)},
		{Label: "Close the window, the filters stay on", Shortcut: ctrl(input.KeyQ), OnInvoke: m.Actions.Close},
		{Label: "Show this help", Shortcut: interact.Shortcut{Key: input.KeyF1}, OnInvoke: func() { m.help(ctx) }},
	}
}

func (m Main) pick() func() {
	if m.Actions.Import == nil {
		return nil
	}
	return func() { m.Actions.Import(nil) }
}

// key draws a key cap.
func key(th *theme.Theme, s string) gowaku.Widget {
	return basic.Container{Color: th.Color.Card, Border: paint.Stroke{Color: th.Color.Hair, Width: 1}, Radius: 5, Padding: geom.Symmetric(7, 1), Child: label(s, th.Text.Caption, th.Color.Ink)}
}

func (m Main) help(ctx gowaku.BuildContext) {
	overlay.ShowDialog(ctx, func(dismiss func()) gowaku.Widget {
		return basic.Builder{Content: func(ctx gowaku.BuildContext) gowaku.Widget {
			th := basic.ThemeOf(ctx)
			var rows []gowaku.Widget
			for _, a := range m.shortcuts(ctx) {
				rows = append(rows, basic.Row{Cross: layout.CrossCenter, Children: []gowaku.Widget{
					basic.Expanded{Child: label(a.Label, th.Text.Body, th.Color.Ink)}, key(th, a.Shortcut.String()),
				}})
			}
			for _, s := range []string{
				"You can also drop your correction on the window.",
				"The volume keys work as usual while the filters are on.",
				"If the sound stays away after a crash, type in a terminal: easycamilla restore",
			} {
				rows = append(rows, label(s, th.Text.Caption, th.Color.Ink2))
			}
			return overlay.Dialog{Title: "Keys and tips", Width: 440, Content: basic.Column{Spacing: theme.Space8, Cross: layout.CrossStretch, Size: layout.MainMin, Children: rows},
				Actions: []gowaku.Widget{control.Button{Label: "Close", Style: control.ButtonPrimary, OnPress: dismiss}}}
		}}
	})
}

// footer shows the keys that work now.
func (m Main) footer(ctx gowaku.BuildContext, th *theme.Theme) gowaku.Widget {
	var hints []gowaku.Widget
	hint := func(k, s string) {
		hints = append(hints, basic.Row{Size: layout.MainMin, Spacing: theme.Space6, Cross: layout.CrossCenter, Children: []gowaku.Widget{key(th, k), label(s, th.Text.Caption, th.Color.Ink2)}})
	}
	closing := "Close"
	if m.toggle() != nil {
		hint("Space", "Switch")
		closing = "Close, filters stay on"
	}
	hint("Ctrl+O", "Import")
	hint("Ctrl+Q", closing)
	setup := control.Button{Label: "Setup", Style: control.ButtonQuiet, OnPress: clicked(ctx, m.Actions.Setup)}
	return basic.Row{Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Expanded{Child: basic.Wrap{Spacing: theme.Space16, RunSpacing: theme.Space6, Children: hints}},
		setup,
		control.Button{Label: "All keys (F1)", Style: control.ButtonQuiet, OnPress: clicked(ctx, func() { m.help(ctx) })},
	}}
}

// notice tells what is wrong and what to do about it, the most urgent first.
func (m Main) notice() gowaku.Widget {
	s, out := m.State.Status, m.output(m.State.Status.Output)
	muted, unfit := false, false
	gone := s.Output != "" && len(m.State.Outputs) > 0
	for _, o := range m.State.Outputs {
		if o.Name == s.Output {
			muted, unfit, gone = o.Muted, !o.Stereo, false
		}
	}
	b := control.InfoBar{Open: true, Severity: control.SeverityWarning}
	missing := ""
	for _, f := range m.State.Findings {
		if !f.OK && !f.Optional && !f.Output { // the output is looked at below, as it is now
			missing = f.What
			break
		}
	}
	switch {
	case s.Silent != "":
		b.Title, b.Message = "The sound is muted", s.Silent
		if b.Action, b.OnAction = "Turn on", m.Actions.Start; s.Fix == "restore" {
			b.Title, b.Action, b.OnAction = "There is no sound", "Restore", m.Actions.Restore
		} else if m.last() == "" {
			b.Action, b.OnAction = "", nil
		}
		if s.Problem != "" {
			b.Severity, b.Title, b.Message = control.SeverityError, "The filters have stopped", s.Silent+" "+s.Problem
		}
	case missing != "" && s.State != session.Running:
		b.Title, b.Message = "This computer needs something first", "This check failed: "+missing+"."
		b.Action, b.OnAction = "Show me", m.Actions.Setup
	case s.State == session.Stopped && gone:
		b.Title, b.Message = out+" is not connected", "Connect it, or choose another output."
		b.Action, b.OnAction = "Choose", m.Actions.Output
	case s.State == session.Stopped && unfit:
		b.Title, b.Message = "The filters cannot play on "+out, "It needs a stereo profile in the sound settings. Or choose another output."
		b.Action, b.OnAction = "Choose", m.Actions.Output
	case s.State == session.Stopped && s.Problem != "":
		b.Severity, b.Title = control.SeverityError, "The filters have stopped"
		b.Message = "Your normal output may be muted for safety. Turn the volume down, unmute it in the sound settings, or apply a profile again. " + s.Problem
	case s.State == session.Waiting:
		b.Title, b.Message = out+" is not connected", "Connect it again and the sound continues, or choose another output."
		if s.Meanwhile != "" {
			b.Title, b.Message = "You are not hearing the filters", "They come on when "+out+" is connected. "+s.Meanwhile
		}
		b.Action, b.OnAction = "Choose", m.Actions.Output
	case s.State == session.Running && !s.InUse:
		b.Title, b.Message = "You are not hearing the filters", "Choose EasyCamilla as the output in the sound settings."
	case s.State == session.Running && s.VolumeProblem != "":
		b.Severity, b.Title = control.SeverityError, out+" does not take your volume or mute"
		b.Message = "The sound may still play. EasyCamilla keeps trying. " + s.VolumeProblem
	case s.State == session.Running && muted:
		b.Title, b.Message = out+" is muted", "Turn its volume down, then unmute it in the sound settings."
	case s.State == session.Running && s.Held > 0:
		b.Title, b.Message = "Softer than usual", daemon.HeldText(s.Held)
		b.Action, b.OnAction = "Normal level", m.Actions.Start
	case s.State == session.Running && s.Open != "":
		b.Title, b.Message = "CamillaDSP is open to other programs", daemon.OpenText
		b.Action, b.OnAction = "Details", m.Actions.Setup
	default:
		return basic.SizedBox{}
	}
	return b
}

// detail is the line under the name: the output with a button to change it,
// or a hint while no filters are active.
func (m Main) detail(ctx gowaku.BuildContext, th *theme.Theme, hint string) gowaku.Widget {
	if hint != "" {
		return label(hint, th.Text.Body, th.Color.Ink2)
	}
	return basic.Row{Spacing: theme.Space4, Cross: layout.CrossCenter, Children: []gowaku.Widget{
		label("Output: "+m.output(m.State.Status.Output), th.Text.Body, th.Color.Ink2),
		control.Button{Label: "Change", Hint: "output", Style: control.ButtonQuiet, OnPress: clicked(ctx, m.Actions.Output)},
	}}
}

// output is the name of a device for people.
func (m Main) output(name string) string {
	for _, o := range m.State.Outputs {
		if o.Name == name {
			return o.Label
		}
	}
	return system.ShortName(name) // not connected
}

// last is the name of the profile that Turn on applies, if it still exists.
func (m Main) last() string {
	if ref := m.State.Status.Last; ref != nil {
		for _, e := range m.State.Library {
			if e.ID == ref.ID {
				return e.Name
			}
		}
	}
	return ""
}

func (m Main) toggle() func() {
	if !m.on() || m.Actions.Switch == nil {
		return nil
	}
	return func() { m.Actions.Switch("") }
}

func label(s string, st text.Style, c geom.Color) gowaku.Widget {
	return basic.Text{Content: s, Style: st.WithColor(c)}
}

func (m Main) header(ctx gowaku.BuildContext, th *theme.Theme) gowaku.Widget {
	s, c := m.State.Status, th.Color
	name, detail := "No filters active", "Choose a profile below, or import a correction."
	if last := m.last(); s.Profile == nil && last != "" {
		detail = "Last used: " + last
	}
	if s.Profile != nil {
		name = s.Name
		detail = ""
	}
	state, color := "Off", c.Ink2
	switch {
	case s.State == session.Running && !s.InUse:
		state, color = "Another output is selected", c.Warning
	case s.State == session.Running:
		state, color = "Running", c.Success
	case s.State == session.Waiting:
		if state, color = "Waiting for the output", c.Warning; s.Meanwhile != "" {
			state = "Waiting, no filters"
		}
	}
	if m.State.Busy != "" {
		state, color = m.State.Busy+"...", c.AccentInk
	}
	var off gowaku.Widget = basic.SizedBox{}
	if s.State == session.Running || s.State == session.Waiting {
		off = control.Button{Label: "Turn off", OnPress: clicked(ctx, m.Actions.Off)}
	} else if m.last() != "" {
		off = control.Button{Label: "Turn on", Style: control.ButtonPrimary, OnPress: clicked(ctx, m.Actions.Start)}
	}
	return basic.Row{Cross: layout.CrossStart, Spacing: theme.Space12, Children: []gowaku.Widget{
		basic.Expanded{Child: basic.Column{Spacing: theme.Space2, Cross: layout.CrossStart, Children: []gowaku.Widget{
			interact.Semantics{Role: semantics.RoleHeading, Level: 1, Label: name, Child: label(name, th.Text.LargeTitle, c.Ink)},
			m.detail(ctx, th, detail),
		}}},
		basic.Container{Color: c.Fill, Radius: 14, Padding: geom.Symmetric(12, 5), Child: basic.Row{Spacing: theme.Space8, Size: layout.MainMin, Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Container{Width: 8, Height: 8, Radius: 4, Color: color},
			label(state, th.Text.Control, c.Ink),
		}}},
		off,
	}}
}

func (m Main) mainSwitch(ctx gowaku.BuildContext, th *theme.Theme) gowaku.Widget {
	half := func(path engine.Path, title, hint string) gowaku.Widget {
		chosen := m.on() && m.State.Status.Path == path
		var press func()
		if m.on() && m.Actions.Switch != nil {
			press = clicked(ctx, func() { m.Actions.Switch(path) })
		}
		var state semantics.State
		if chosen {
			state = semantics.Selected
		}
		return basic.Expanded{Child: interact.Pressable{Label: title, Role: semantics.RoleRadio, State: state, OnPress: press, Build: func(p interact.PressState) gowaku.Widget {
			c := th.Color
			ground, ink, ink2 := geom.Color{}, c.Ink, c.Ink2
			if p.Hovered && !chosen {
				ground = c.Fill
			}
			if chosen {
				ground, ink, ink2 = c.Accent, c.OnAccent, c.OnAccent
			} else if !m.on() {
				ink = c.Ink2
			}
			var border paint.Stroke
			if p.FocusVisible {
				border = paint.Stroke{Color: c.AccentInk, Width: 2}
			}
			return basic.AnimatedContainer{Duration: 120 * time.Millisecond, Color: ground, Border: border, Radius: 12, Height: 112, Child: basic.Center{
				Child: basic.Column{Spacing: theme.Space4, Size: layout.MainMin, Cross: layout.CrossCenter, Children: []gowaku.Widget{
					label(title, text.Style{Size: 24, Weight: 700, LineHeight: 1.25}, ink),
					label(hint, th.Text.Caption, ink2),
				}},
			}}
		}}}
	}
	return basic.Column{Cross: layout.CrossStretch, Children: []gowaku.Widget{
		basic.Container{Color: th.Color.Card, Border: paint.Stroke{Color: th.Color.Hair, Width: 1}, Radius: 16, Padding: geom.All(4), Child: basic.Row{Spacing: theme.Space4, Children: []gowaku.Widget{
			half(engine.Filtered, "Filters on", "With your correction"),
			half(engine.Bypassed, "Bypassed", "Original sound"),
		}}},
	}}
}

func (m Main) levels(ctx gowaku.BuildContext, th *theme.Theme) gowaku.Widget {
	s, c := m.State.Status, th.Color
	title := "Match loudness"
	if m.on() && !s.NoMatch {
		title += fmt.Sprintf("  (bypass %.1f dB)", s.BypassGain)
	}
	quality := ""
	if m.on() {
		quality = "No clipping, no dropouts"
		if s.Clipped > 0 || s.Dropouts > 0 {
			quality = fmt.Sprintf("%d clipped samples, %d dropouts", s.Clipped, s.Dropouts)
		}
	}
	var match func(bool)
	if m.Actions.Match != nil {
		match = func(on bool) { clicked(ctx, func() { m.Actions.Match(on) })() }
	}
	return basic.Row{Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Expanded{Child: control.Checkbox{Label: title, Value: !s.NoMatch, OnChange: match}},
		label(quality, th.Text.Body, c.Ink2),
	}}
}

func (m Main) library(ctx gowaku.BuildContext, th *theme.Theme) gowaku.Widget {
	c := th.Color
	var rows []gowaku.Widget
	for i, e := range m.State.Library {
		if i > 0 {
			rows = append(rows, basic.Divider{})
		}
		rows = append(rows, m.row(ctx, th, e))
	}
	var body gowaku.Widget = basic.Container{Color: c.Card, Border: paint.Stroke{Color: c.Hair, Width: 1}, Radius: 12, Child: basic.Column{Cross: layout.CrossStretch, Children: rows}}
	if len(rows) == 0 && !m.State.Loaded {
		body = basic.SizedBox{}
	} else if len(rows) == 0 {
		body = basic.Padding{Insets: geom.Symmetric(0, 28), Child: basic.Column{Spacing: theme.Space4, Cross: layout.CrossStretch, Children: []gowaku.Widget{
			basic.Center{Child: label("Drop your correction here", th.Text.Headline, c.Ink)},
			basic.Center{Child: label("Files from Cavern QuickEQ, Room EQ Wizard, AutoEq and similar programs.", th.Text.Caption, c.Ink2)},
		}}}
	}
	return basic.Column{Spacing: theme.Space10, Cross: layout.CrossStretch, Children: []gowaku.Widget{
		basic.Row{Cross: layout.CrossCenter, Children: []gowaku.Widget{
			basic.Expanded{Child: interact.Semantics{Role: semantics.RoleHeading, Level: 2, Label: "Library", Child: label("Library", th.Text.Title, c.Ink)}},
			control.Button{Label: "Import...", OnPress: clicked(ctx, m.pick())},
		}},
		basic.Expanded{Child: basic.Scroll{Child: body}},
	}}
}

func (m Main) row(ctx gowaku.BuildContext, th *theme.Theme, e library.Entry) gowaku.Widget {
	c := th.Color
	active := m.State.Status.Profile != nil && m.State.Status.Profile.ID == e.ID
	detail := ""
	if active {
		e.Current = m.State.Status.Profile.Version // the one that plays
	}
	for _, v := range e.Versions {
		if v.Number == e.Current {
			kind := fmt.Sprintf("FIR, %g kHz", float64(v.Rate)/1000)
			if v.Kind == importer.Text {
				kind = "EQ filters, every sample rate"
			} else if v.Channels != 2 {
				kind += fmt.Sprintf(", %d channels", v.Channels)
			}
			var rates []string
			for _, r := range v.Converted() {
				rates = append(rates, fmt.Sprintf("%g", float64(r)/1000))
			}
			if len(rates) > 0 { // short, so that it stays on one line
				kind += ", converted to " + strings.Join(rates, " and ") + " kHz"
			}
			detail = kind + ", imported " + when(v.Imported, m.State.Now)
			if len(e.Versions) > 1 {
				detail += fmt.Sprintf(", version %d of %d", e.Current, len(e.Versions))
			}
		}
	}
	act := func(f func(string)) func() {
		if f == nil {
			return nil
		}
		return clicked(ctx, func() { f(e.ID) })
	}
	var end gowaku.Widget = control.Button{Label: "Apply", Hint: e.Name, OnPress: act(m.Actions.Apply)}
	if active {
		end = basic.Padding{Insets: geom.Symmetric(12, 0), Child: label("Active", th.Text.Control, c.Success)}
	}
	return gowaku.Keyed(e.ID, basic.Padding{Insets: geom.Symmetric(16, 10), Child: basic.Row{Spacing: theme.Space8, Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Expanded{Child: basic.Column{Spacing: theme.Space2, Cross: layout.CrossStart, Children: []gowaku.Widget{
			label(e.Name, th.Text.Headline, c.Ink),
			label(detail, th.Text.Caption, c.Ink2),
		}}},
		end,
		basic.Builder{Content: func(ctx gowaku.BuildContext) gowaku.Widget {
			return control.Button{Label: "More", Hint: e.Name, Style: control.ButtonQuiet, OnPress: clicked(ctx, func() { m.Actions.More(ctx, e.ID) })}
		}},
	}}})
}

func when(t, now time.Time) string {
	y1, d1 := t.Year(), t.YearDay()
	y2, d2 := now.Year(), now.YearDay()
	if y1 == y2 && d1 == d2 {
		return "today " + t.Format("15:04")
	}
	return t.Format("2 Jan 2006")
}
