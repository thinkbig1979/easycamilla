package system

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Output is a device that the filters can play on.
type Output struct {
	Name     string // for PipeWire
	Label    string // for people
	Hardware bool
	Stereo   bool // has a left and a right channel that we can connect, and no others
	Channels int  // 0: not known
	Muted    bool
}

// Outputs lists the connected devices, without our own virtual one.
func Outputs() ([]Output, error) {
	all, err := sinks()
	if err != nil {
		return nil, err
	}
	links, err := run("pw-link", "-i")
	if err != nil {
		return nil, err
	}
	return outputs(all, links), nil
}

func outputs(all map[string]sink, links string) []Output {
	var list []Output
	for name, s := range all {
		if name == InputSink || !s.connected {
			continue
		}
		list = append(list, Output{name, label(all, name, s), s.hardware, stereo(links, name) && s.channels <= 2, s.channels, s.mute})
	}
	slices.SortFunc(list, func(a, b Output) int { return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Name, b.Name)) })
	return list
}

// label is the name of a device for people. "Speaker" is clearer than the name
// of the chip, if there is only one.
func label(all map[string]sink, name string, s sink) string {
	same := 0
	for _, x := range all {
		if x.port == s.port {
			same++
		}
	}
	if same > 1 {
		return cmp.Or(s.description, name)
	}
	return cmp.Or(s.port, s.description, name)
}

// ShortName shortens a PipeWire name such as
// alsa_output.pci-0000_00_1f.3-...HiFi__Speaker__sink to Speaker.
func ShortName(s string) string {
	if p := strings.Split(strings.TrimSuffix(s, "__sink"), "__"); len(p) > 1 {
		return p[len(p)-1]
	}
	return s
}

// Unfit says in a few words why the filters cannot play on it, or nothing.
func (o Output) Unfit() string {
	switch {
	case o.Stereo:
		return ""
	case o.Channels > 2:
		return fmt.Sprintf("%d channels, needs a stereo profile", o.Channels)
	}
	return "no left and right channel"
}

const stereoFix = "Choose a stereo profile for this device in the sound settings, such as Analog Stereo Output"

func tooMany(label string, channels int) error {
	return fmt.Errorf("%s has %d channels, the filters need an output with two. %s", label, channels, stereoFix)
}

// CheckOutput explains why the filters cannot play on an output.
func CheckOutput(name string, allowVirtual bool) error {
	all, err := Outputs()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(o Output) bool { return o.Name == name })
	switch {
	case i < 0:
		return fmt.Errorf("output %q: %w", name, ErrNoOutput)
	case !all[i].Hardware && !allowVirtual:
		return fmt.Errorf("%s is not a real device. It may send the sound back and cause feedback", all[i].Label)
	case all[i].Channels > 2:
		return tooMany(all[i].Label, all[i].Channels)
	case !all[i].Stereo:
		return fmt.Errorf("%s has no left and right channel. Choose a stereo profile for it in the sound settings, not Pro Audio", all[i].Label)
	}
	return nil
}

// SetOutput makes another device the output. The engine must be stopped, so
// that nothing plays meanwhile. now is the level from before the change: the
// device never gets louder than that, and a mute stays. Turning the filters off
// then leaves the sound on this device, so that is what the file says, before
// anything can play there.
func (r *Route) SetOutput(name string, now level) error {
	old := *r
	r.Output, r.Previous, r.synced = name, name, level{}
	err := r.take(now)
	if err == nil {
		err = r.save()
	}
	if err != nil {
		*r = old
	}
	return err
}

const toneRate = 48000

// tone is one soft beep for the left channel, or two for the right, as
// 32-bit float stereo. The other channel is silent.
func tone(right bool) []byte {
	const beep, gap, level = 0.35, 0.15, 0.05 // seconds, seconds, -26 dBFS
	beeps, channel := 1, 0
	if right {
		beeps, channel = 2, 1
	}
	var out []byte
	for range beeps {
		for i := range int((beep + gap) * toneRate) {
			t := float64(i) / toneRate
			// Fades of 30 ms, so that it does not click.
			v := level * math.Sin(2*math.Pi*600*t) * max(0, min(1, t/0.03, (beep-t)/0.03))
			frame := [2]float32{}
			frame[channel] = float32(v)
			out = binary.LittleEndian.AppendUint32(out, math.Float32bits(frame[0]))
			out = binary.LittleEndian.AppendUint32(out, math.Float32bits(frame[1]))
		}
	}
	return out
}

// TestTone plays a soft beep on one side of an output, and waits for the end.
func TestTone(sink string, right bool) error {
	cmd := exec.Command("pacat", "--playback", "--device="+sink, "--raw", "--format=float32le", fmt.Sprintf("--rate=%d", toneRate), "--channels=2",
		"--channel-map=front-left,front-right", "--latency-msec=60", "--client-name="+appName, "--stream-name=Test tone")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	var message strings.Builder
	cmd.Stderr = &message
	if err := cmd.Start(); err != nil {
		return err
	}
	timeout := time.AfterFunc(6*time.Second, func() { _ = cmd.Process.Kill() })
	defer timeout.Stop()
	_, err = io.Copy(in, strings.NewReader(string(tone(right))))
	if err := errors.Join(err, in.Close(), cmd.Wait()); err != nil {
		return fmt.Errorf("the test tone could not be played: %w %s", err, strings.TrimSpace(message.String()))
	}
	return nil
}
