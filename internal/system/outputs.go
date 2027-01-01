package system

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Output is a device that the filters can play on.
type Output struct {
	Name     string // for PipeWire
	Label    string // for people
	Hardware bool
	Stereo   bool // has a left and a right channel that we can connect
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
	ports := map[string]int{}
	for _, s := range all {
		ports[s.port]++
	}
	var list []Output
	for name, s := range all {
		if name == InputSink || !s.connected {
			continue
		}
		// "Speaker" is clearer than the name of the chip, if there is one.
		label := cmp.Or(s.port, s.description, name)
		if ports[s.port] > 1 {
			label = cmp.Or(s.description, name)
		}
		list = append(list, Output{name, label, s.hardware, stereo(links, name), s.mute})
	}
	slices.SortFunc(list, func(a, b Output) int { return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Name, b.Name)) })
	return list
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
	case !all[i].Stereo:
		return fmt.Errorf("%s has no left and right channel. Choose a stereo profile for it in the sound settings, not Pro Audio", all[i].Label)
	}
	return nil
}

// SetOutput makes another device the output. The engine must be stopped, so
// that nothing plays meanwhile. The device never gets louder by this: it takes
// its own volume or that of the old output, whichever is lower.
func (r *Route) SetOutput(name string) error {
	now, err := readLevel(InputSink)
	if err != nil {
		return err
	}
	device, err := readLevel(name)
	if err != nil {
		return err
	}
	if mutedByUs(r.Dir) == name {
		device.mute = false
	}
	highest := slices.Max(now.volume)
	for i, v := range device.volume {
		device.volume[i] = min(v, highest)
	}
	if err := setLevel(name, device); err != nil {
		return err
	}
	if !device.mute && mutedFileHolds(r.Dir, name) {
		_ = os.Remove(filepath.Join(r.Dir, mutedFile))
	}
	if err := setLevel(InputSink, device); err != nil {
		return err
	}
	r.Output, r.synced = name, device
	return nil
}

func mutedFileHolds(dir, name string) bool {
	b, err := os.ReadFile(filepath.Join(dir, mutedFile))
	return err == nil && string(b) == name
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
		"--channel-map=front-left,front-right", "--latency-msec=60", "--client-name=EasyCamilla", "--stream-name=Test tone")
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
