package system

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Finding is the result of one check of the computer.
type Finding struct {
	What string
	// Engine means that installing CamillaDSP solves it.
	Engine bool
	// Output means that it is about the chosen output, and not about the computer.
	Output bool
	OK     bool
	// Optional means that the filters work without it.
	Optional bool
	Detail   string
	Fix      string
}

// packages that hold the commands we use, per family of distributions.
var packages = map[string]map[string]string{
	"debian": {"pactl": "sudo apt install pulseaudio-utils", "pacat": "sudo apt install pulseaudio-utils", "pw-link": "sudo apt install pipewire-bin", "pw-metadata": "sudo apt install pipewire-bin"},
	"fedora": {"pactl": "sudo dnf install pulseaudio-utils", "pacat": "sudo dnf install pulseaudio-utils", "pw-link": "sudo dnf install pipewire-utils", "pw-metadata": "sudo dnf install pipewire-utils"},
	"arch":   {"pactl": "sudo pacman -S libpulse", "pacat": "sudo pacman -S libpulse", "pw-link": "sudo pacman -S pipewire", "pw-metadata": "sudo pacman -S pipewire"},
}

// family finds the distribution in the text of /etc/os-release.
func family(osRelease string) string {
	var ids []string
	for line := range strings.Lines(osRelease) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && (k == "ID" || k == "ID_LIKE") {
			ids = append(ids, strings.Fields(strings.Trim(v, `"'`))...)
		}
	}
	for _, id := range ids {
		if id == "ubuntu" {
			id = "debian"
		}
		if packages[id] != nil {
			return id
		}
	}
	return ""
}

var versionNumber = regexp.MustCompile(`(\d+)\.(\d+)\.\d+`)

// recent reports whether a CamillaDSP version has what we need.
func recent(version string) bool {
	m := versionNumber.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major == 4 && minor >= 1
}

const probe = `devices:
  samplerate: 48000
  chunksize: 1024
  capture: {type: PipeWire, channels: 2}
  playback: {type: PipeWire, channels: 2}
`

// Doctor checks what the filters need. It changes nothing.
func Doctor(engine, output string) []Finding {
	var list []Finding
	add := func(f Finding) bool { list = append(list, f); return f.OK }

	release, _ := os.ReadFile("/etc/os-release")
	install := packages[family(string(release))]
	commands := true
	for _, c := range []string{"pactl", "pacat", "pw-link", "pw-metadata"} {
		_, err := exec.LookPath(c)
		fix := install[c]
		if fix == "" {
			fix = "Install the package of your distribution that holds " + c
		}
		commands = add(Finding{What: "Command " + c, OK: err == nil, Fix: fix}) && commands
	}

	const engineFix = "Download the tested version, in a terminal: easycamilla install-engine"
	if version, err := run(engine, "--version"); err != nil {
		add(Finding{What: "CamillaDSP", Detail: "not found, or it does not start", Engine: true, Fix: engineFix})
	} else if add(Finding{What: "CamillaDSP 4.1 or a later 4.x", OK: recent(version), Detail: version, Engine: true, Fix: engineFix}) {
		var err error
		if dir, e := os.MkdirTemp("", "easycamilla-"); e != nil {
			err = e
		} else {
			defer os.RemoveAll(dir)
			file := filepath.Join(dir, "probe.yml")
			if err = os.WriteFile(file, []byte(probe), 0o600); err == nil {
				_, err = run(engine, "--check", file)
			}
		}
		add(Finding{What: "CamillaDSP supports PipeWire", OK: err == nil, Engine: true, Fix: engineFix})
	}
	if !commands {
		return list
	}

	info, err := run("pactl", "info")
	if !add(Finding{What: "PipeWire is the sound system", OK: err == nil && strings.Contains(info, "on PipeWire"),
		Detail: field(info, "Server Name:"), Fix: "Switch to PipeWire with WirePlumber and pipewire-pulse, see the documentation of your distribution"}) {
		return list
	}
	rate, err := GraphRate()
	add(Finding{What: "Sample rate", OK: err == nil, Detail: fmt.Sprintf("%d Hz, export your filters at this rate", rate), Fix: "Check that the pipewire service runs"})

	all, err := sinks()
	if !add(Finding{What: "List of outputs", OK: err == nil, Fix: "Update pactl to version 16 or later"}) {
		return list
	}
	if output == "" {
		if output, _ = DefaultSink(); output == InputSink {
			add(Finding{What: "Output device", Optional: true, Detail: "not checked, because the filters are on", Fix: "To check it: easycamilla off, then easycamilla doctor"})
			return list
		}
	}
	const other = "choose another output. In a terminal: easycamilla output <name>"
	s, ok := all[output]
	if !ok {
		add(Finding{What: "Chosen output: " + ShortName(output), Output: true, Detail: "not connected", Fix: "Connect it, or " + other})
		return list
	}
	name := label(all, output, s)
	if !add(Finding{What: "Output is a real device", Output: true, OK: s.hardware, Detail: name, Fix: "It may send the sound back and cause feedback, so " + other}) {
		return list
	}
	if s.channels > len(ports) {
		add(Finding{What: "Output has two channels", Output: true, Detail: fmt.Sprintf("%s has %d", name, s.channels), Fix: stereoFix})
		return list
	}
	links, _ := run("pw-link", "-i")
	add(Finding{What: "Output has a left and a right channel", Output: true, OK: stereo(links, output), Detail: name,
		Fix: "Choose a stereo profile for this device in the sound settings, not Pro Audio"})
	_, err = run("systemctl", "--user", "show-environment")
	add(Finding{What: "Start at login", OK: err == nil, Optional: true, Fix: "Needs systemd. Without it, start the filters yourself after login"})
	return list
}

func stereo(links, output string) bool {
	lines := strings.Fields(links)
	return slices.Contains(lines, output+":playback_FL") && slices.Contains(lines, output+":playback_FR")
}

func field(text, name string) string {
	for line := range strings.Lines(text) {
		if v, ok := strings.CutPrefix(line, name); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
