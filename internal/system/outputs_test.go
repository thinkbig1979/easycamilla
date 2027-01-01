package system

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestTonePlaysOnOneSide(t *testing.T) {
	for _, right := range []bool{false, true} {
		b := tone(right)
		var peak [2]float64
		var last [2]float64
		jump := 0.0
		for i := 0; i < len(b); i += 8 {
			for c := range 2 {
				v := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i+4*c:])))
				peak[c], jump, last[c] = max(peak[c], math.Abs(v)), max(jump, math.Abs(v-last[c])), v
			}
		}
		on, off := 0, 1
		if right {
			on, off = 1, 0
		}
		if peak[off] != 0 || peak[on] > .0501 || peak[on] < .045 || jump > .005 {
			t.Errorf("right=%v: peaks %v, largest step %v", right, peak, jump)
		}
	}
}

func TestOutputsHaveClearNames(t *testing.T) {
	all := map[string]sink{
		InputSink: {connected: true}, "hdmi": {connected: false, port: "HDMI"},
		"speaker": {connected: true, hardware: true, port: "Speaker", description: "Chip Speaker"},
		"dac1":    {connected: true, port: "Analog Output", description: "DAC one"}, "dac2": {connected: true, port: "Analog Output", description: "DAC two"},
		"plain": {connected: true},
	}
	var got []string
	for _, o := range outputs(all, "speaker:playback_FL\nspeaker:playback_FR\n") {
		got = append(got, o.Label)
		if o.Stereo != (o.Name == "speaker") {
			t.Errorf("%+v", o)
		}
	}
	if want := "[DAC one DAC two Speaker plain]"; len(got) != 4 || "["+got[0]+" "+got[1]+" "+got[2]+" "+got[3]+"]" != want {
		t.Errorf("got %v, want %s", got, want)
	}
}
