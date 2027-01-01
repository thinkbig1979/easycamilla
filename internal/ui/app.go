package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/bankai-tensei/gowaku"
	"github.com/bankai-tensei/gowaku/geom"
	"github.com/bankai-tensei/gowaku/layout"
	"github.com/bankai-tensei/gowaku/text"
	"github.com/bankai-tensei/gowaku/theme"
	"github.com/bankai-tensei/gowaku/widgets/basic"
	"github.com/bankai-tensei/gowaku/widgets/control"
	"github.com/bankai-tensei/gowaku/widgets/field"
	"github.com/bankai-tensei/gowaku/widgets/interact"
	"github.com/bankai-tensei/gowaku/widgets/overlay"

	"easycamilla/internal/client"
	"easycamilla/internal/daemon"
	"easycamilla/internal/engine"
	"easycamilla/internal/library"
	"easycamilla/internal/system"
	"easycamilla/packaging"
)

// Backend is what the window needs from the rest of the app.
type Backend interface {
	Status() (daemon.Status, error)
	Call(daemon.Request) (daemon.Response, error)
	Outputs() ([]system.Output, error)
	TestTone(right bool) error
	Restore() (muted string, err error)

	List() ([]library.Entry, error)
	Check(path string) (client.Preview, error)
	Import(path, name string) (library.Entry, error)
	Reimport(id, path string) (library.Entry, error)
	Use(id string, version int) (library.Entry, error)
	Rename(id, name string) error
	Remove(id string) error

	Doctor() ([]system.Finding, error)
	InstallEngine() error
	Autostart() bool
	SetAutostart(on bool) error
}

// Run opens the window and returns when it is closed.
func Run(b Backend) error {
	var icon []image.Image
	if img, err := png.Decode(bytes.NewReader(packaging.Icon)); err == nil {
		icon = append(icon, img)
	}
	err := gowaku.Run(gowaku.App{Icon: icon, Title: "EasyCamilla", AppID: "easycamilla", Width: 680, Height: 640, MinSize: geom.Size{W: 560, H: 560},
		Home: App{Backend: b, Close: gowaku.Quit}})
	if err != nil {
		return fmt.Errorf("cannot open the window: %w. The commands work without it, see: easycamilla help", err)
	}
	return nil
}

// App is the window with its behaviour.
type App struct {
	gowaku.StatefulBase
	Backend Backend
	Close   func()
	// Sync runs the work at once instead of in the background, for tests.
	Sync bool
}

func (App) CreateState() gowaku.State { return &appState{} }

type appState struct {
	gowaku.StateBase
	app    App
	post   func(func())
	jobs   chan func()
	cancel context.CancelFunc
	view   State
}

func (s *appState) InitState() {
	s.app, s.post = s.Widget().(App), s.Poster()
	s.view.Now = time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	if !s.app.Sync {
		// One job at a time, in the order of the clicks.
		s.jobs = make(chan func(), 64)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case f := <-s.jobs:
					f()
				}
			}
		}()
		go func() {
			for tick := time.NewTicker(500 * time.Millisecond); ; {
				s.refresh()
				select {
				case <-ctx.Done():
					tick.Stop()
					return
				case <-tick.C:
				}
			}
		}()
	}
	s.background("", s.diagnose, nil)
}

func (s *appState) Dispose() { s.cancel() }

// refresh reads what the window shows. It runs outside the UI goroutine.
func (s *appState) refresh() {
	status, err := s.app.Backend.Status()
	if err != nil {
		status.Problem = err.Error()
	}
	list, err := s.app.Backend.List()
	if err != nil && status.Problem == "" {
		status.Problem = err.Error()
	}
	outputs, err := s.app.Backend.Outputs()
	if err != nil && status.Problem == "" {
		status.Problem = err.Error()
	}
	s.post(func() {
		v := s.view
		v.Status, v.Library, v.Outputs, v.Loaded = status, list, outputs, true
		if y, d := time.Now(), v.Now; y.YearDay() != d.YearDay() {
			v.Now = y
		}
		if !reflect.DeepEqual(v, s.view) {
			s.SetState(func() { s.view = v })
		}
	})
}

func (s *appState) diagnose() error {
	list, err := s.app.Backend.Doctor()
	s.post(func() { s.SetState(func() { s.view.Findings = list }) })
	return err
}

// background runs f outside the UI goroutine, shows an error, and then runs
// done on the UI goroutine. busy is shown meanwhile.
func (s *appState) background(busy string, f func() error, done func()) {
	if busy != "" {
		s.SetState(func() { s.view.Busy = busy })
	}
	job := func() {
		err := f()
		s.refresh()
		s.post(func() {
			if busy != "" {
				s.SetState(func() { s.view.Busy = "" })
			}
			if err != nil {
				s.failed(err)
			} else if done != nil {
				done()
			}
		})
	}
	if s.app.Sync {
		job()
		return
	}
	s.jobs <- job
}

func (s *appState) dialog(d func(dismiss func()) overlay.Dialog) {
	overlay.ShowDialog(s.Context(), func(dismiss func()) gowaku.Widget { return d(dismiss) })
}

func button(label string, style control.ButtonStyle, press func()) gowaku.Widget {
	return control.Button{Label: label, Style: style, OnPress: press}
}

func then(a, b func()) func() { return func() { a(); b() } }

func (s *appState) failed(err error) {
	s.dialog(func(dismiss func()) overlay.Dialog {
		return overlay.Dialog{Title: "That did not work", Message: sentence(err), Width: 440, Actions: []gowaku.Widget{button("Close", control.ButtonPrimary, dismiss)}}
	})
}

func sentence(err error) string {
	m := strings.TrimSpace(err.Error())
	return strings.ToUpper(m[:1]) + m[1:]
}

// call sends a request, and puts its question to the user.
func (s *appState) call(busy string, q daemon.Request, done func()) {
	var r daemon.Response
	s.background(busy, func() (err error) { r, err = s.app.Backend.Call(q); return err }, func() {
		if r.Confirm == "" {
			s.muted(r.Muted)
			if done != nil {
				done()
			}
			return
		}
		s.dialog(func(dismiss func()) overlay.Dialog {
			return overlay.Dialog{Title: "This gets louder", Message: r.Confirm + " Turn the volume down first.", Width: 400, Actions: []gowaku.Widget{
				button("Cancel", control.ButtonNormal, dismiss),
				button("Continue", control.ButtonPrimary, then(dismiss, func() { q.Confirmed = &r.Louder; s.call(busy, q, done) })),
			}}
		})
	})
}

// muted tells that an output was muted for safety.
func (s *appState) muted(name string) {
	if name != "" {
		overlay.ShowToast(s.Context(), overlay.Toast{Message: Main{State: s.view}.output(name) + " is muted. Turn the volume down, then unmute it.", Duration: 10 * time.Second})
	}
}

// restore gives players their normal output back after a crash.
func (s *appState) restore() {
	muted := ""
	s.background("Restoring", func() (err error) { muted, err = s.app.Backend.Restore(); return err }, func() { s.muted(muted) })
}

func (s *appState) apply(id string) {
	s.call("Applying", daemon.Request{Op: "apply", Profile: daemon.Ref{ID: id}}, nil)
}

// pickExport asks for the .yml file of an export.
func (s *appState) pickExport(then func(path string)) {
	d := gowaku.FileDialog{Title: "Choose the .yml file from Cavern", Filters: []gowaku.FileFilter{{Name: "Cavern export", Patterns: []string{"*.yml", "*.yaml"}}}}
	gowaku.ShowFileDialog(s.Context(), d, func(paths []string, err error) {
		if errors.Is(err, gowaku.ErrNoFileDialog) {
			s.failed(errors.New("this desktop has no file dialog. Drop the export on the window instead"))
		} else if err != nil {
			s.failed(err)
		} else if len(paths) > 0 {
			then(paths[0])
		}
	})
}

// dropped chooses the export among dropped files: a folder, or the .yml.
func dropped(paths []string) (string, error) {
	var found []string
	for _, p := range paths {
		if x := strings.ToLower(filepath.Ext(p)); x == ".yml" || x == ".yaml" {
			found = append(found, p)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(paths) == 1 && !strings.EqualFold(filepath.Ext(paths[0]), ".wav"):
		return paths[0], nil
	case len(found) > 1:
		return "", errors.New("drop one export at a time")
	}
	return "", errors.New("the .yml file is missing. Drop the whole folder of the export, or its .yml file")
}

func (s *appState) importFiles(paths []string) {
	if paths == nil {
		s.pickExport(s.preview)
		return
	}
	path, err := dropped(paths)
	if err != nil {
		s.failed(err)
		return
	}
	s.preview(path)
}

// preview shows the result of the checks before anything is imported.
func (s *appState) preview(path string) {
	var v client.Preview
	s.background("Checking", func() (err error) { v, err = s.app.Backend.Check(path); return err }, func() {
		name := v.Name
		add := func(apply bool) {
			var e library.Entry
			s.background("Importing", func() (err error) { e, err = s.app.Backend.Import(path, name); return err }, func() {
				if apply {
					s.apply(e.ID)
				}
			})
		}
		s.dialog(func(dismiss func()) overlay.Dialog {
			actions := []gowaku.Widget{button("Cancel", control.ButtonNormal, dismiss)}
			if len(v.Warnings) == 0 {
				actions = append(actions, button("Import only", control.ButtonNormal, then(dismiss, func() { add(false) })), button("Import and apply", control.ButtonPrimary, then(dismiss, func() { add(true) })))
			} else {
				actions = append(actions, button("Import only", control.ButtonPrimary, then(dismiss, func() { add(false) })))
			}
			return overlay.Dialog{Title: "Import these filters?", Width: 480, Actions: actions, Content: themed(func(th *theme.Theme) gowaku.Widget {
				rows := []gowaku.Widget{field.Input{Label: "Name", Value: name, Autofocus: true, OnChange: func(n string) { name = n }}}
				for _, f := range v.Facts {
					rows = append(rows, label(f, th.Text.Body, th.Color.Ink))
				}
				for _, w := range v.Warnings {
					rows = append(rows, control.InfoBar{Open: true, Severity: control.SeverityWarning, Title: "Note", Message: w + "."})
				}
				return column(rows...)
			})}
		})
	})
}

func themed(f func(*theme.Theme) gowaku.Widget) gowaku.Widget {
	return basic.Builder{Content: func(ctx gowaku.BuildContext) gowaku.Widget { return f(basic.ThemeOf(ctx)) }}
}

func column(rows ...gowaku.Widget) gowaku.Widget {
	return basic.Column{Spacing: theme.Space8, Cross: layout.CrossStretch, Size: layout.MainMin, Children: rows}
}

func (s *appState) entry(id string) (library.Entry, bool) {
	for _, e := range s.view.Library {
		if e.ID == id {
			return e, true
		}
	}
	return library.Entry{}, false
}

// more opens the menu of a profile below its button.
func (s *appState) more(ctx gowaku.BuildContext, id string) {
	e, ok := s.entry(id)
	if !ok {
		return
	}
	active := s.view.Status.Profile != nil && s.view.Status.Profile.ID == id
	// A new version of the active profile is heard at once.
	changed := func() {
		if active {
			s.apply(id)
		}
	}
	item := func(label string, f func()) overlay.MenuItem {
		return overlay.MenuItem{Action: interact.Action{Label: label, OnInvoke: f}}
	}
	items := []overlay.MenuItem{
		item("Rename...", func() { s.rename(e) }),
		item("Replace with a new export...", func() {
			s.pickExport(func(path string) {
				s.background("Importing", func() error { _, err := s.app.Backend.Reimport(id, path); return err }, changed)
			})
		}),
	}
	if len(e.Versions) > 1 {
		var versions []overlay.MenuItem
		for _, v := range e.Versions {
			versions = append(versions, overlay.MenuItem{Action: interact.Action{
				Label: fmt.Sprintf("Version %d, %s", v.Number, when(v.Imported, s.view.Now)), Checkable: true, Checked: v.Number == e.Current,
				OnInvoke: func() {
					s.background("", func() error { _, err := s.app.Backend.Use(id, v.Number); return err }, changed)
				},
			}})
		}
		items = append(items, overlay.MenuItem{Action: interact.Action{Label: "Versions"}, Items: versions})
	}
	remove := item("Remove...", func() { s.remove(e) })
	if active {
		remove = item("Remove (turn the filters off first)", nil)
	}
	overlay.ShowMenuBelow(ctx, ctx.RenderObject(), append(items, overlay.MenuItem{Separator: true}, remove), false)
}

func (s *appState) rename(e library.Entry) {
	name := e.Name
	s.dialog(func(dismiss func()) overlay.Dialog {
		save := then(dismiss, func() {
			s.background("", func() error { return s.app.Backend.Rename(e.ID, name) }, nil)
		})
		return overlay.Dialog{Title: "Rename profile", Content: field.Input{Label: "Name", Value: name, Autofocus: true, OnChange: func(n string) { name = n }, OnSubmit: func(string) { save() }},
			Actions: []gowaku.Widget{button("Cancel", control.ButtonNormal, dismiss), button("Rename", control.ButtonPrimary, save)}}
	})
}

func (s *appState) remove(e library.Entry) {
	s.dialog(func(dismiss func()) overlay.Dialog {
		return overlay.Dialog{Title: "Remove " + e.Name + "?", Message: "This removes the copy in the library. Your original export from Cavern stays where it is.",
			Actions: []gowaku.Widget{button("Cancel", control.ButtonNormal, dismiss), button("Remove", control.ButtonDanger, then(dismiss, func() {
				s.background("", func() error { return s.app.Backend.Remove(e.ID) }, nil)
			}))}}
	})
}

// output chooses a device and tests it. The dialog stays open, to try several.
func (s *appState) output() {
	s.dialog(func(dismiss func()) overlay.Dialog {
		return overlay.Dialog{Title: "Output", Width: 440, Content: outputChoice{app: s}, Actions: []gowaku.Widget{button("Close", control.ButtonPrimary, dismiss)}}
	})
}

// outputChoice is the content of the dialog, which follows the state.
type outputChoice struct {
	gowaku.StatefulBase
	app *appState
}

func (outputChoice) CreateState() gowaku.State { return &outputChoiceState{} }

type outputChoiceState struct {
	gowaku.StateBase
	chosen string // until the change is done
	beeps  bool   // a tone is playing
}

func (c *outputChoiceState) InitState() {
	c.NewPeriodicTicker(500*time.Millisecond, func(time.Duration) { c.SetState(func() {}) })
}

func (c *outputChoiceState) Build(ctx gowaku.BuildContext) gowaku.Widget {
	s, th := c.Widget().(outputChoice).app, basic.ThemeOf(ctx)
	current := s.view.Status.Output
	if c.chosen != "" {
		current = c.chosen
	}
	var options []control.RadioOption[string]
	muted := false
	for _, o := range s.view.Outputs {
		l := o.Label
		if !o.Stereo {
			l += " (" + o.Unfit() + ")"
		}
		options = append(options, control.RadioOption[string]{Value: o.Name, Label: l, Disabled: !o.Stereo})
		muted = muted || o.Name == current && o.Muted
	}
	done := func(f func()) func() {
		return func() {
			if c.Mounted() {
				c.SetState(f)
			}
		}
	}
	choose := func(name string) {
		c.SetState(func() { c.chosen = name })
		reset := done(func() { c.chosen = "" })
		s.background("Changing output", func() error {
			_, err := s.app.Backend.Call(daemon.Request{Op: "set", Output: &name})
			s.post(reset)
			return err
		}, nil)
	}
	beep := func(right bool) func() {
		if c.beeps || c.chosen != "" {
			return nil
		}
		return func() {
			c.SetState(func() { c.beeps = true })
			reset := done(func() { c.beeps = false })
			s.background("", func() error { err := s.app.Backend.TestTone(right); s.post(reset); return err }, nil)
		}
	}
	if c.chosen != "" {
		choose = nil
	}
	rows := []gowaku.Widget{
		control.RadioGroup[string]{Label: "Output", Value: current, Options: options, OnChange: choose},
		label("The volume of the new output is never higher than it is now.", th.Text.Caption, th.Color.Ink2),
		basic.Divider{},
		label("Test the speakers", th.Text.Headline, th.Color.Ink),
		basic.Row{Spacing: theme.Space8, Children: []gowaku.Widget{button("Left, one beep", control.ButtonNormal, beep(false)), button("Right, two beeps", control.ButtonNormal, beep(true))}},
		label("If the beeps come from the wrong side, swap the cables of your speakers. Otherwise each speaker gets the filter of the other one.", th.Text.Caption, th.Color.Ink2),
	}
	if muted {
		rows = append(rows, control.InfoBar{Open: true, Severity: control.SeverityWarning, Title: "This output is muted", Message: "Turn its volume down, then unmute it in the sound settings."})
	}
	return column(rows...)
}

// setup shows what this computer has and lacks.
func (s *appState) setup() {
	s.background("Checking", s.diagnose, func() {
		list, auto := s.view.Findings, s.app.Backend.Autostart()
		s.dialog(func(dismiss func()) overlay.Dialog {
			title, engineMissing := "This computer is ready", false
			for _, f := range list {
				if !f.OK && !f.Optional {
					title = "Something is missing"
					engineMissing = engineMissing || f.Engine
				}
			}
			actions := []gowaku.Widget{button("Close", control.ButtonNormal, dismiss)}
			if engineMissing {
				actions = append(actions, button("Install CamillaDSP", control.ButtonPrimary, then(dismiss, func() {
					s.background("Downloading CamillaDSP", s.app.Backend.InstallEngine, s.setup)
				})))
			} else {
				actions = append([]gowaku.Widget{button("Check again", control.ButtonNormal, then(dismiss, s.setup))}, actions...)
			}
			return overlay.Dialog{Title: title, Width: 520, Actions: actions, Content: themed(func(th *theme.Theme) gowaku.Widget {
				var rows []gowaku.Widget
				for _, f := range list {
					switch {
					case f.OK:
						rows = append(rows, finding(th, f, th.Text.Body, th.Color.Ink2, th.Color.Success))
					case f.Engine:
						rows = append(rows, finding(th, f, th.Text.Headline, th.Color.Danger, th.Color.Danger), label("EasyCamilla can download it for you from the official page, and verifies it. About 3 MB, no password needed.", th.Text.Caption, th.Color.Ink2))
					default:
						rows = append(rows, finding(th, f, th.Text.Headline, th.Color.Danger, th.Color.Danger), label(f.Fix, th.Text.Caption, th.Color.Ink2))
					}
				}
				rows = append(rows, autostart{on: auto, set: func(on bool, undo func()) {
					s.background("", func() error {
						err := s.app.Backend.SetAutostart(on)
						if err != nil {
							s.post(undo)
						}
						return err
					}, nil)
				}})
				return column(rows...)
			})}
		})
	})
}

func finding(th *theme.Theme, f system.Finding, st text.Style, ink, dot geom.Color) gowaku.Widget {
	word := "Found"
	if !f.OK {
		word = "Missing"
	}
	return basic.Row{Spacing: theme.Space8, Cross: layout.CrossCenter, Children: []gowaku.Widget{
		basic.Container{Width: 8, Height: 8, Radius: 4, Color: dot},
		basic.Expanded{Child: label(f.What, st, ink)},
		label(word, th.Text.Caption, ink),
	}}
}

// autostart is the checkbox of the setup dialog, which outlives one build.
type autostart struct {
	gowaku.StatefulBase
	on  bool
	set func(on bool, undo func())
}

func (a autostart) CreateState() gowaku.State { return &autostartState{on: a.on} }

type autostartState struct {
	gowaku.StateBase
	on bool
}

func (s *autostartState) Build(gowaku.BuildContext) gowaku.Widget {
	return control.Checkbox{Label: "Turn the last profile on when I log in", Value: s.on, OnChange: func(on bool) {
		s.SetState(func() { s.on = on })
		s.Widget().(autostart).set(on, func() {
			if s.Mounted() {
				s.SetState(func() { s.on = !on })
			}
		})
	}}
}

func (s *appState) Build(gowaku.BuildContext) gowaku.Widget {
	a := Actions{
		Import: s.importFiles, More: s.more, Setup: s.setup, Close: s.app.Close,
		Switch: func(p engine.Path) { s.call("", daemon.Request{Op: "switch", Path: p}, nil) },
	}
	if s.view.Busy == "" {
		a.Apply = s.apply
		a.Match = func(on bool) { off := !on; s.call("", daemon.Request{Op: "set", NoMatch: &off}, nil) }
		a.Undo = func() { s.call("Applying", daemon.Request{Op: "undo"}, nil) }
		a.Start = func() { s.call("Starting", daemon.Request{Op: "start"}, nil) }
		a.Off = func() { s.call("", daemon.Request{Op: "off"}, nil) }
		a.Output = s.output
		a.Restore = s.restore
	}
	return Main{State: s.view, Actions: a}
}
