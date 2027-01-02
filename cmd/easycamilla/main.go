// easycamilla applies room correction and other ready-made corrections with
// CamillaDSP, and switches them on and off while you listen.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"easycamilla/internal/analysis"
	"easycamilla/internal/client"
	"easycamilla/internal/daemon"
	"easycamilla/internal/download"
	"easycamilla/internal/engine"
	"easycamilla/internal/importer"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
	"easycamilla/internal/ui"
)

const usage = `Usage: easycamilla             open the window
       easycamilla <command>

Listen
  listen                       switch the filters with the space bar
  on | bypass | toggle         switch from a script or a shortcut
  status                       show what is active
  off                          stop, and restore the normal sound

Profiles
  check <files>                check a correction, change nothing
  import <files> [name]        copy a correction to the library
  list                         show the library
  apply <profile>              use a profile, also after a restart
  start                        turn the last profile on again
  undo                         go back to the previous profile
  reimport <profile> <files>   add a new version of a profile
  use <profile> <version>      make another version current
  rename <profile> <name>
  remove <profile>

Settings
  doctor                       check what this computer needs for the filters
  install-engine               download the tested version of CamillaDSP
  match on|off                 match the loudness of bypass
  offset <dB>                  adjust the bypass level, -6 to 6
  outputs                      list the output devices
  output <name>                play on another device, also while the filters are on
  test left|right              beep on one side: once left, twice right
  service install|remove       start at login
  restore                      restore the sound after a crash
  version

-y before the command answers yes to questions about louder sound.
<files> is one of these, or a folder that holds just that:
  the .yml file of a Cavern export
  a text file with EQ filters, or one for left and one for right
  a stereo WAV file with filters, or one WAV file for left and one for right
  (the name can also end in .irs)

If the names do not say which filter is for the left speaker, you are asked.
In a script, answer before the command:
  -left <file>   this one is for the left speaker. In a stereo file: -left 1 or 2
  -both          use the only filter for both sides
`

// version is set by scripts/package.sh.
var version = "development"

var (
	app  *client.Client
	yes  bool
	left string // answers to the questions of an import
	both bool
)

func main() {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.BoolVar(&yes, "y", false, "")
	flag.StringVar(&left, "left", "", "")
	flag.BoolVar(&both, "both", false, "")
	flag.Parse()
	if err := run(flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", importer.Printable(err.Error()))
		os.Exit(1)
	}
}

func run(args []string) (err error) {
	if app, err = client.New(); err != nil {
		return err
	}
	if len(args) == 0 {
		if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
			return ui.Run(app)
		}
		flag.Usage()
		os.Exit(2)
	}
	cmd, args := args[0], args[1:]
	arity := map[string][2]int{"listen": {}, "on": {}, "bypass": {}, "toggle": {}, "status": {}, "off": {}, "check": {1, 2},
		"import": {1, 3}, "list": {}, "apply": {1, 1}, "undo": {}, "start": {}, "reimport": {2, 3}, "use": {2, 2}, "rename": {2, 2},
		"remove": {1, 1}, "match": {1, 1}, "offset": {1, 1}, "output": {1, 1}, "outputs": {}, "test": {1, 1}, "service": {1, 1}, "restore": {}, "daemon": {}, "leave": {}, "doctor": {}, "install-engine": {}, "version": {}, "help": {}}
	if n, ok := arity[cmd]; !ok || len(args) < n[0] || len(args) > n[1] {
		flag.Usage()
		os.Exit(2)
	}
	if (left != "" || both) && !slices.Contains([]string{"check", "import", "reimport"}, cmd) {
		return fmt.Errorf("-left and -both answer a question of an import, not of %s", cmd)
	}
	entry := func() (library.Entry, error) { return app.Find(args[0]) }
	switch cmd {
	case "daemon":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGPIPE)
		defer stop()
		return daemon.Run(ctx, app.Dirs)
	case "version":
		fmt.Println("EasyCamilla " + version)
	case "help":
		fmt.Print(usage)
	case "doctor":
		return doctor()
	case "restore":
		muted, err := system.Restore()
		if err == nil {
			fmt.Println("The normal sound is restored.")
			mutedNote(muted)
		}
		return err
	case "leave": // before the program is removed
		muted, err := app.Leave()
		if err == nil {
			mutedNote(muted)
		}
		return err
	case "check":
		src, rest := source(args)
		if len(rest) > 0 {
			return fmt.Errorf("check one correction at a time, %s is too much", rest[0])
		}
		b, err := app.Open(src)
		if err != nil {
			return err
		}
		report(b)
	case "import":
		src, rest := source(args)
		name := ""
		if len(rest) > 1 {
			return errors.New("too many names. Put a name with spaces between quotes")
		} else if len(rest) == 1 {
			name = rest[0]
		}
		src, err := answered(src)
		if err != nil {
			return err
		}
		e, err := app.Import(src, name)
		if err != nil {
			return err
		}
		fmt.Printf("Imported %q. To use it: easycamilla apply %s\n", e.Name, e.ID)
	case "list":
		list, err := app.List()
		active := daemon.Ref{}
		if r, err := daemon.Call(app.Dirs, daemon.Request{Op: "status"}); err == nil && r.Status.Profile != nil {
			active = *r.Status.Profile
		}
		// Of the active profile, show the version that plays.
		for i, e := range list {
			if e.ID == active.ID {
				list[i].Current = active.Version
			}
		}
		for _, e := range list {
			v := e.Versions[len(e.Versions)-1]
			for _, x := range e.Versions {
				if x.Number == e.Current {
					v = x
				}
			}
			mark := " "
			if e.ID == active.ID {
				mark = "*"
			}
			rate := fmt.Sprintf("%d Hz", v.Rate)
			if v.Kind == importer.Text {
				rate = "every sample rate"
			}
			for _, r := range v.Converted() {
				rate += fmt.Sprintf(", also converted to %d Hz", r)
			}
			fmt.Printf("%s %-24s %-28s version %d of %d, %s, imported %s\n", mark, e.ID, e.Name, e.Current, len(e.Versions), rate, v.Imported.Format("2006-01-02 15:04"))
		}
		if len(list) == 0 && err == nil {
			fmt.Println("The library is empty. Add a correction: easycamilla import <files>")
		}
		return err
	case "apply":
		e, err := entry()
		if err != nil {
			return err
		}
		r, err := ask(daemon.Request{Op: "apply", Profile: daemon.Ref{ID: e.ID}})
		if err == nil {
			show(r.Status)
		}
		return err
	case "undo", "start":
		r, err := ask(daemon.Request{Op: cmd})
		if err == nil {
			show(r.Status)
		}
		return err
	case "reimport":
		e, err := entry()
		if err != nil {
			return err
		}
		src, rest := source(args[1:])
		if len(rest) > 0 {
			return fmt.Errorf("one version at a time, %s is too much", rest[0])
		}
		if src, err = answered(src); err != nil {
			return err
		}
		if e, err = app.Reimport(e.ID, src); err != nil {
			return err
		}
		fmt.Printf("%q now has version %d. To use it: easycamilla apply %s\n", e.Name, e.Current, e.ID)
	case "use":
		e, err := entry()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(args[1])
		if err != nil {
			return fmt.Errorf("%q is not a version number", args[1])
		}
		if e, err = app.Use(e.ID, n); err != nil {
			return err
		}
		fmt.Printf("%q is set to version %d. To use it: easycamilla apply %s\n", e.Name, e.Current, e.ID)
	case "rename":
		e, err := entry()
		if err != nil {
			return err
		}
		return app.Rename(e.ID, args[1])
	case "remove":
		e, err := entry()
		if err != nil {
			return err
		}
		if err := app.CanRemove(e.ID); err != nil {
			return err
		}
		if !confirm(fmt.Sprintf("Remove %q with %d version(s) from the library? Your original files stay.", e.Name, len(e.Versions))) {
			return errors.New("cancelled")
		}
		return app.Remove(e.ID)
	case "on", "bypass", "toggle":
		path := map[string]engine.Path{"on": engine.Filtered, "bypass": engine.Bypassed}[cmd]
		r, err := daemon.Call(app.Dirs, daemon.Request{Op: "switch", Path: path})
		if err == nil {
			fmt.Println(r.Status.Path)
		}
		return err
	case "status":
		s, err := app.Status()
		if err != nil {
			return err
		}
		show(s)
	case "off":
		r, err := ask(daemon.Request{Op: "off"})
		if err == nil {
			fmt.Println("The filters are off.")
			mutedNote(r.Muted)
			if r.Muted == "" && r.Status.Silent != "" {
				fmt.Println("NOTE:", r.Status.Silent)
			}
		}
		return err
	case "match":
		off := args[0] == "off"
		if !off && args[0] != "on" {
			return errors.New("use: match on, or match off")
		}
		return set(daemon.Request{NoMatch: &off})
	case "offset":
		v, err := strconv.ParseFloat(args[0], 64)
		if err != nil {
			return fmt.Errorf("%q is not a number", args[0])
		}
		return set(daemon.Request{Offset: &v})
	case "output":
		return set(daemon.Request{Output: &args[0]})
	case "outputs":
		s, err := app.Status()
		if err != nil {
			return err
		}
		list, err := app.Outputs()
		for _, o := range list {
			mark, note := " ", ""
			if o.Name == s.Output {
				mark = "*"
			}
			if !o.Stereo {
				note = "  (" + o.Unfit() + ")"
			}
			fmt.Printf("%s %s\n    %s%s\n", mark, o.Label, o.Name, note)
		}
		return err
	case "test":
		if args[0] != "left" && args[0] != "right" {
			return errors.New("use: test left, or test right")
		}
		return app.TestTone(args[0] == "right")
	case "service":
		if args[0] != "install" && args[0] != "remove" {
			return errors.New("use: service install, or service remove")
		}
		if err := app.SetAutostart(args[0] == "install"); err != nil {
			return err
		}
		fmt.Println("Start at login:", args[0] == "install")
	case "install-engine":
		fmt.Println("Downloading CamillaDSP " + download.Version + " from its official page...")
		if err := app.InstallEngine(); err != nil {
			return err
		}
		fmt.Println("Installed. Next: easycamilla doctor")
	case "listen":
		return listen()
	}
	return nil
}

func doctor() error {
	list, err := app.Doctor()
	missing := 0
	for _, f := range list {
		mark := "ok     "
		if !f.OK && f.Optional {
			mark = "no     "
		} else if !f.OK {
			mark = "MISSING"
			missing++
		}
		fmt.Print(mark, "  ", f.What)
		if f.Detail != "" {
			fmt.Print(": ", f.Detail)
		}
		fmt.Println()
		if !f.OK {
			fmt.Println("         ->", f.Fix)
		}
	}
	if err == nil && missing > 0 {
		return fmt.Errorf("%d thing(s) to fix, then run: easycamilla doctor", missing)
	} else if err == nil {
		fmt.Println("\nThis computer is ready. Next: easycamilla import <files>")
	}
	return err
}

func set(q daemon.Request) error {
	q.Op = "set"
	r, err := ask(q)
	if err == nil {
		show(r.Status)
	}
	return err
}

// ask sends a request, and puts its question to the user.
func ask(q daemon.Request) (daemon.Response, error) {
	for range 5 {
		r, err := app.Call(q)
		if r.Instead != "" && confirm(r.Offer) {
			if _, err = app.Call(daemon.Request{Op: "set", Output: &r.Instead}); err == nil {
				continue
			}
		}
		if err != nil || r.Confirm == "" {
			return r, err
		}
		if !confirm(r.Confirm + " Turn the volume down first. Continue?") {
			return r, errors.New("cancelled")
		}
		q.Confirmed = &r.Louder // asked again if it is more by now
	}
	return daemon.Response{}, errors.New("the filters keep changing, try again")
}

func confirm(question string) bool {
	return yes || strings.EqualFold(answer(question+" [y/N] "), "y")
}

func answer(question string) string {
	fmt.Print(question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(line)
}

// source takes the files of a correction from the arguments: one, or several
// text or WAV files. The rest is something else, such as a name.
func source(args []string) (src importer.Source, rest []string) {
	n := 1
	several := func(s string) bool {
		return slices.Contains([]string{".wav", ".irs", ".txt"}, strings.ToLower(filepath.Ext(s)))
	}
	for several(args[0]) && n < len(args) && several(args[n]) {
		n++
	}
	return importer.Source{Paths: args[:n], Left: left, Both: both}, args[n:]
}

// answered asks what the files do not say. -y is no answer to this.
func answered(src importer.Source) (importer.Source, error) {
	b, err := app.Open(src)
	if err != nil {
		return src, err
	}
	if _, note, err := app.ForThisComputer(b); err != nil {
		fmt.Println("NOTE: these filters cannot be applied now:", err)
	} else if note != "" {
		fmt.Println(note + ".")
	}
	for _, f := range b.Facts {
		fmt.Println(f)
	}
	for _, f := range b.Unused {
		fmt.Println("Not used:", f)
	}
	for i, l := range b.Ignored {
		if i == 0 {
			fmt.Println("These lines do nothing, as in other programs:")
		}
		fmt.Println("  " + l)
	}
	labels := importer.Labels(b.Sides)
	switch {
	case b.Ask:
		switch answer(fmt.Sprintf("Which filter is for the LEFT speaker?\n  1  %s\n  2  %s\nType 1 or 2: ", labels[0], labels[1])) {
		case "1":
			src.Left = b.Sides[0]
		case "2":
			src.Left = b.Sides[1]
		default:
			return src, fmt.Errorf("nothing is imported: %w. In a script, use: easycamilla -left <file> import ...", importer.ErrSides)
		}
		fmt.Println()
	case b.AskBoth:
		if !strings.EqualFold(answer("This is one filter: "+importer.Clean(b.Sides[0])+". Use it for both sides? [y/N] "), "y") {
			return src, fmt.Errorf("nothing is imported: %w. In a script, use: easycamilla -both import ...", importer.ErrBoth)
		}
		src.Both = true
	case len(b.Sides) == 2:
		fmt.Printf("Left: %s\nRight: %s\n", labels[0], labels[1])
	}
	return src, nil
}

func mutedNote(sink string) {
	if sink != "" {
		fmt.Printf("%s is MUTED. Sound without the filters can be much louder:\nturn the volume down, then unmute it.\n", sink)
	}
}

func report(b *importer.Bundle) {
	p, note, err := app.ForThisComputer(b)
	if err != nil {
		p = b.Profile
		fmt.Println("These filters cannot be applied now:", err)
	}
	a := analysis.Analyse(p)
	b.Sides = importer.Labels(b.Sides)
	rate := fmt.Sprintf("%d Hz", b.Rate)
	if b.AnyRate {
		rate = "every sample rate"
	}
	fmt.Printf("%s: %d channels, %s\n", b.Name, len(p.Channels), rate)
	if note != "" {
		fmt.Println(" ", note)
	}
	for _, f := range b.Facts {
		fmt.Println(" ", f)
	}
	for ch, chain := range p.Channels {
		var names []string
		for _, f := range chain {
			names = append(names, importer.Clean(f.Name))
		}
		fmt.Printf("  channel %d: %s, highest gain %.1f dB, loudness %.1f dB\n", ch, strings.Join(names, " + "), a.PeakGain[ch], a.Loudness[ch])
	}
	switch {
	case b.Ask:
		fmt.Printf("  %v: %s, %s. The import asks.\n", importer.ErrSides, b.Sides[0], b.Sides[1])
	case b.AskBoth:
		fmt.Printf("  one filter: %s. The import asks if it is for both sides.\n", b.Sides[0])
	case len(b.Sides) == 2:
		fmt.Printf("  left: %s\n  right: %s\n", b.Sides[0], b.Sides[1])
	}
	fmt.Printf("  bypass level: %.1f dB\n", a.Trim)
	if a.Attenuation < 0 {
		fmt.Printf("  both paths lowered by %.1f dB to prevent overload\n", -a.Attenuation)
	}
	for _, f := range b.Unused {
		fmt.Println("  not used:", f)
	}
	for _, l := range b.Ignored {
		fmt.Println("  does nothing:", l)
	}
	for _, w := range p.Warnings {
		fmt.Println("  warning:", w)
	}
}

func show(s daemon.Status) {
	if s.State == session.Stopped {
		fmt.Println("The filters are off.")
		if s.Silent != "" {
			fmt.Printf("NOTE: %s\nTo do that: easycamilla %s\n", s.Silent, strings.Join(slices.Compact([]string{"start", s.Fix}), ", or easycamilla "))
		}
	} else {
		fmt.Println(line(s))
		if s.Profile != nil {
			fmt.Printf("Profile: %s (version %d)\n", s.Name, s.Profile.Version)
		}
		fmt.Println("Output:", s.Output)
		if s.State == session.Running {
			fmt.Printf("Bypass level: %.1f dB", s.BypassGain)
			if s.NoMatch {
				fmt.Print(", loudness is NOT matched")
			}
			fmt.Println()
		}
		if s.VolumeProblem != "" {
			fmt.Println("NOTE:", advice(s))
		}
		if s.Meanwhile != "" {
			fmt.Println("NOTE:", s.Meanwhile)
		}
		if s.Held > 0 {
			fmt.Println("NOTE:", daemon.HeldText(s.Held), "For the normal level: easycamilla start")
		}
		if s.Open != "" {
			fmt.Printf("NOTE: %s (%s)\n", daemon.OpenText, s.Open)
		}
		if m, _ := system.Muted(s.Output); m && s.VolumeProblem == "" {
			fmt.Println("NOTE:", advice(s))
		}
	}
	if s.Problem != "" {
		fmt.Println("Last problem:", s.Problem)
	}
	if s.State == session.Stopped {
		fmt.Println("\nNext: easycamilla start, or easycamilla list and easycamilla apply <profile>")
	} else {
		fmt.Println("\nNext: easycamilla listen   switch with the space bar\n      easycamilla off      turn the filters off")
	}
}

// advice tells what to do in a situation that needs the user.
func advice(s daemon.Status) string {
	switch {
	case s.Meanwhile != "":
		return s.Meanwhile
	case s.State == session.Waiting:
		return "Connect the output again and the sound continues."
	case s.State == session.Running && !s.InUse:
		return "Choose EasyCamilla as the output in the sound settings."
	}
	if s.VolumeProblem != "" {
		return "The output does not take your volume or mute, so the sound may still play: " + s.VolumeProblem
	}
	if muted, _ := system.Muted(s.Output); muted && s.State == session.Running {
		return "The output is muted: turn its volume down, then unmute it in the sound settings."
	}
	if s.Held > 0 {
		return daemon.HeldText(s.Held)
	}
	return ""
}

func line(s daemon.Status) string {
	switch {
	case s.State == session.Stopped:
		return "The filters are off."
	case s.Meanwhile != "":
		return "Without filters, " + string(s.State)
	case s.State != session.Running:
		return "Silent, " + string(s.State)
	case !s.InUse:
		return "NOT IN USE: another output is selected in the sound settings"
	case s.Path == "":
		return "Unknown"
	}
	return fmt.Sprintf("%-10s  clipped samples: %d  dropouts: %d", s.Path, s.Clipped, s.Dropouts)
}

func listen() error {
	r, err := daemon.Call(app.Dirs, daemon.Request{Op: "status"})
	if err != nil {
		return fmt.Errorf("%w, start with: easycamilla apply <profile>", err)
	}
	if r.Status.State == session.Stopped {
		return errors.New("the filters are off, start with: easycamilla apply <profile>")
	}
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		old, err := term.MakeRaw(fd)
		if err != nil {
			return err
		}
		defer term.Restore(fd, old)
	}
	width := func() int {
		if w, _, err := term.GetSize(fd); err == nil && w > 0 {
			return w
		}
		return 80
	}
	drawn := 0
	draw := func(lines ...string) {
		if drawn > 1 {
			fmt.Printf("\x1b[%dA", drawn-1)
		}
		w := width()
		for i, l := range lines {
			if r := []rune(l); len(r) >= w {
				l = string(r[:w-1]) // a wrapped line would break the redraw
			}
			if i > 0 {
				fmt.Print("\r\n")
			}
			fmt.Print("\r\x1b[K", l)
		}
		drawn = len(lines)
	}
	defer fmt.Print("\r\n")
	keys := make(chan byte)
	go func() {
		defer close(keys)
		for b := make([]byte, 1); ; {
			if n, err := os.Stdin.Read(b); err != nil {
				return
			} else if n == 1 {
				keys <- b[0]
			}
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	note := advice(r.Status)
	question, louder := false, daemon.Louder{}
	for {
		s := r.Status
		hints := "Space switch   f filters on   b bypass   o turn off   q close, filters stay on"
		if s.State == session.Waiting {
			hints = "o turn off   q close, keeps waiting"
		}
		if question {
			hints = "Press o again to turn off, any other key to cancel"
		}
		draw(s.Name, "  "+line(s), "  "+note, hints)
		if s.State == session.Stopped {
			return errors.New(s.Problem + "\nIf there is no sound, turn the volume down and unmute your output.")
		}
		q := daemon.Request{Op: "status"}
		select {
		case k, ok := <-keys:
			if !ok || k == 3 || k == 4 || k == 'q' && !question {
				return nil
			}
			asked := question
			if question = false; asked && k != 'o' {
				note = advice(s)
				continue
			}
			switch k {
			case ' ':
				q.Op = "switch"
			case 'f':
				q.Op, q.Path = "switch", engine.Filtered
			case 'b':
				q.Op, q.Path = "switch", engine.Bypassed
			case 'o':
				if q.Op = "off"; asked {
					q.Confirmed = &louder
				}
			default:
				continue
			}
		case <-tick.C:
		}
		call := app.Call
		if q.Op == "status" || q.Op == "switch" {
			call = func(q daemon.Request) (daemon.Response, error) { return daemon.Call(app.Dirs, q) } // starts nothing
		}
		next, err := call(q)
		if err != nil && q.Op == "status" {
			return err
		}
		if next.Status.State != "" {
			r = next
		}
		switch {
		case question:
		case next.Confirm != "":
			note, question, louder = next.Confirm+" Turn the volume down first.", true, next.Louder
		case err != nil:
			note = err.Error()
		case q.Op == "off":
			draw("", "", "", "The filters are off. Start again with: easycamilla start")
			if next.Muted != "" {
				fmt.Print("\r\n", next.Muted, " is MUTED. Turn the volume down, then unmute it.")
			}
			return nil
		default:
			note = advice(r.Status)
		}
	}
}
