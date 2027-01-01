// Package client is what the window and the command line share: the library,
// and access to the background process.
package client

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"easycamilla/internal/analysis"
	"easycamilla/internal/atomicfile"
	"easycamilla/internal/daemon"
	"easycamilla/internal/download"
	"easycamilla/internal/importer"
	"easycamilla/internal/library"
	"easycamilla/internal/session"
	"easycamilla/internal/system"
)

type Client struct {
	*library.Library
	Dirs daemon.Dirs
}

func New() (*Client, error) {
	dirs, err := daemon.DefaultDirs()
	if err != nil {
		return nil, err
	}
	system.CheckMuted() // the user may have unmuted the output since the last time
	lib, err := library.Open(dirs.Profiles())
	return &Client{lib, dirs}, err
}

// Status does not start the background process.
func (c *Client) Status() (daemon.Status, error) {
	r, err := daemon.Call(c.Dirs, daemon.Request{Op: "status"})
	if errors.Is(err, daemon.ErrNotRunning) {
		return daemon.OfflineStatus(c.Dirs), nil
	}
	return r.Status, err
}

// Call starts the background process if needed. One of another version, which
// was running while the program was replaced, is ended first: that mutes the
// output. The new one turns the filters on again if they were on, and so the
// output. Only a request that changes something does this, looking does not.
func (c *Client) Call(q daemon.Request) (daemon.Response, error) {
	if c.otherVersion() {
		if err := daemon.End(c.Dirs); err != nil {
			return daemon.Response{}, err
		}
	}
	if err := c.ensure(); err != nil {
		return daemon.Response{}, err
	}
	return daemon.Call(c.Dirs, q)
}

func (c *Client) Remove(id string) error {
	if err := c.CanRemove(id); err != nil {
		return err
	}
	return c.Library.Remove(id)
}

// Restore gives players the normal output again after a crash. It returns the
// output if that is muted.
func (c *Client) Restore() (muted string, err error) { return system.Restore() }

// otherVersion reports whether a background process of another version runs.
func (c *Client) otherVersion() bool {
	r, err := daemon.Call(c.Dirs, daemon.Request{Op: "status"})
	return err == nil && r.Version != daemon.Protocol
}

// Leave prepares for the removal of the program. Players are on their normal
// output again, muted if that is louder than it was, and nothing of us runs or
// starts any more. It does not start a background process for this.
func (c *Client) Leave() (muted string, err error) {
	muted, err = c.turnOff()
	// Also if that failed: a program that is gone must not start at login.
	if c.Autostart() && c.SetAutostart(false) != nil {
		// Without systemd, or without a session: the files are all there is.
		_ = os.Remove(filepath.Join(filepath.Dir(c.unitPath()), "default.target.wants", unit))
		_ = os.Remove(c.unitPath())
	}
	return muted, err
}

func (c *Client) turnOff() (muted string, err error) {
	if !c.otherVersion() {
		r, err := daemon.Call(c.Dirs, daemon.Request{Op: "leave"})
		if muted = r.Muted; err != nil && !errors.Is(err, daemon.ErrNotRunning) {
			return muted, err
		}
	}
	if err := daemon.End(c.Dirs); err != nil {
		return muted, err
	}
	why, err := system.FindSilence()
	if err != nil {
		return muted, err
	}
	// Muted now, or since the last logout.
	if muted = cmp.Or(muted, why.Muted); why.Stuck {
		return system.Restore()
	}
	return muted, nil
}

// CanRemove refuses the active profile.
func (c *Client) CanRemove(id string) error {
	if s, err := c.Status(); err != nil {
		return err
	} else if s.Profile != nil && s.Profile.ID == id {
		return fmt.Errorf("%q is active, apply another profile or turn the filters off first", s.Name)
	}
	return nil
}

// Preview is the result of a check of a correction, before it is imported.
type Preview struct {
	Name     string
	Kind     importer.Kind
	Facts    []string
	Warnings []string
	// Sides are the filters of a WAV import, the left one first. Ask is set if
	// the user must choose: the import refuses to guess.
	Sides []string
	Ask   bool
	// AskBoth is set if the user must say that one filter is for both sides.
	AskBoth bool
	Ignored []string // lines of a text file that do nothing
	Unused  []string // files that are not used, with the reason
}

// atRate adds the sample rate of the audio system, for a text file.
func atRate(src importer.Source) importer.Source {
	src.Rate, _ = system.GraphRate() // not known: the default
	return src
}

// Open reads a correction for this computer, and changes nothing.
func (c *Client) Open(src importer.Source) (*importer.Bundle, error) {
	return importer.Open(atRate(src))
}

func (c *Client) Import(src importer.Source, name string) (library.Entry, error) {
	return c.Library.Import(atRate(src), name)
}

func (c *Client) Reimport(id string, src importer.Source) (library.Entry, error) {
	return c.Library.Reimport(id, atRate(src))
}

func (c *Client) Check(src importer.Source) (Preview, error) {
	p, err := c.Open(src)
	if err != nil {
		return Preview{}, err
	}
	plays, note, err := c.ForThisComputer(p)
	problem := ""
	if err != nil { // such as surround. It can be imported, and not applied.
		plays, problem = p.Profile, importer.Clean(err.Error())
	}
	a := analysis.Analyse(plays)
	v := Preview{Name: p.Name, Kind: p.Kind, Warnings: p.Warnings, Sides: p.Sides, Ask: p.Ask, AskBoth: p.AskBoth, Facts: p.Facts, Ignored: p.Ignored, Unused: p.Unused}
	if p.Kind == importer.Cavern {
		v.Facts = sides(p.Profile)
	}
	switch {
	case note != "":
		v.Facts = append(v.Facts, note)
	case p.AnyRate:
		v.Facts = append(v.Facts, "Works at every sample rate")
	case p.Kind == importer.Text: // it says itself what changes with the rate
	default:
		v.Facts = append(v.Facts, fmt.Sprintf("FIR filters for %g kHz, all files are complete", float64(p.Rate)/1000))
	}
	if a.Trim < -1 {
		v.Facts = append(v.Facts, fmt.Sprintf("The filters make the sound %.0f dB softer, bypass is matched to that", -a.Trim))
	}
	if a.Attenuation < 0 {
		v.Facts = append(v.Facts, fmt.Sprintf("Lowered by %.1f dB to prevent overload", -a.Attenuation))
	}
	if len(p.Channels) != 2 {
		v.Warnings = append(v.Warnings, "Only stereo can be used for now")
	}
	if problem != "" && len(p.Channels) == 2 {
		v.Warnings = append(v.Warnings, problem)
	}
	return v, nil
}

// ForThisComputer gives a correction at the sample rate of the audio system, as
// it will play, and tells if WAV filters are converted for that.
func (c *Client) ForThisComputer(b *importer.Bundle) (p *importer.Profile, note string, err error) {
	p = b.Profile
	from := b.Converted // by the import of a text file
	if rate, unknown := system.GraphRate(); unknown == nil && b.Kind != importer.Text && rate != p.Rate {
		from = p.Rate
		if p, err = importer.Convert(p, rate); err != nil {
			return nil, "", err
		}
	}
	if from != 0 {
		note = fmt.Sprintf("WAV filters converted from %g to %g kHz, the rate of your system", float64(from)/1000, float64(p.Rate)/1000)
	}
	return p, note, nil
}

// sides tells which files each speaker gets.
func sides(p *importer.Profile) (facts []string) {
	for ch, chain := range p.Channels {
		var names []string
		for _, f := range chain {
			if f.Path != "" {
				names = append(names, importer.Clean(filepath.Base(f.Path)))
			} else {
				names = append(names, fmt.Sprintf("delay of %g samples", f.Delay))
			}
		}
		side := fmt.Sprintf("Channel %d", ch+1)
		if len(p.Channels) == 2 {
			side = []string{"Left", "Right"}[ch]
		}
		facts = append(facts, side+": "+strings.Join(names, " + "))
	}
	return facts
}

func (c *Client) Doctor() ([]system.Finding, error) { return daemon.Doctor(c.Dirs) }

// InstallEngine downloads CamillaDSP into our own folder.
func (c *Client) InstallEngine() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return download.Engine(ctx, c.Dirs.Data)
}

// Outputs lists the devices that can be chosen.
func (c *Client) Outputs() ([]system.Output, error) { return daemon.Outputs(c.Dirs) }

// TestTone beeps on one side of the output: through the filters if they are
// on, so that it tests the whole path.
func (c *Client) TestTone(right bool) error {
	s, err := c.Status()
	if err != nil {
		return err
	}
	switch s.State {
	case session.Running:
		return system.TestTone(system.InputSink, right)
	case session.Waiting:
		return system.ErrNoOutput
	}
	if s.Output == "" {
		if s.Output, err = system.DefaultSink(); err != nil {
			return err
		}
	}
	return system.TestTone(s.Output, right)
}

const unit = "easycamilla.service"

func (c *Client) unitPath() string {
	return filepath.Join(filepath.Dir(c.Dirs.Config), "systemd", "user", unit)
}

// ensure starts the background process if needed.
func (c *Client) ensure() error {
	running := func() bool {
		_, err := daemon.Call(c.Dirs, daemon.Request{Op: "status"})
		return !errors.Is(err, daemon.ErrNotRunning)
	}
	if running() {
		return nil
	}
	logFile := filepath.Join(c.Dirs.State, "daemon.log")
	if c.Autostart() {
		if err := ctl("start", unit); err != nil {
			return err
		}
		logFile = "journalctl --user -u " + unit
	} else {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		log, err := os.Create(logFile)
		if err != nil {
			return err
		}
		defer log.Close()
		cmd := exec.Command(self, "daemon")
		cmd.Stdout, cmd.Stderr, cmd.Dir = log, log, "/"
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // survives this window or terminal
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }() // no zombie while the window is open
	}
	for range 100 {
		if running() {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("the background process did not start, see: %s", logFile)
}

func ctl(args ...string) error {
	if out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return nil
}

// Autostart reports whether the last profile starts at login.
func (c *Client) Autostart() bool {
	_, err := os.Stat(c.unitPath())
	return err == nil
}

func (c *Client) SetAutostart(on bool) error {
	if !on {
		// Without --now: the filters stay on until logout.
		if err := ctl("disable", unit); err != nil {
			return err
		}
		return errors.Join(os.Remove(c.unitPath()), ctl("daemon-reload"))
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	text := fmt.Sprintf(`[Unit]
Description=EasyCamilla room correction
After=pipewire-pulse.service wireplumber.service
Wants=pipewire-pulse.service

[Service]
ExecStart="%s" daemon
# The daemon moves players first and then stops CamillaDSP itself.
KillMode=mixed
Restart=on-failure
RestartSec=1
# Only has an effect if the process was killed.
ExecStopPost="%[1]s" restore

[Install]
WantedBy=default.target
`, strings.ReplaceAll(self, "%", "%%"))
	if err := os.MkdirAll(filepath.Dir(c.unitPath()), 0o755); err != nil {
		return err
	}
	if err := atomicfile.Write(c.unitPath(), []byte(text)); err != nil {
		return err
	}
	if err := errors.Join(ctl("daemon-reload"), ctl("enable", unit)); err != nil {
		return errors.Join(err, os.Remove(c.unitPath()))
	}
	return nil
}
