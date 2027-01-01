package system

import (
	"slices"
	"strings"
	"testing"
)

const good = `easycamilla_input:monitor_FL
  |-> easycamilla-capture:input_FL
easycamilla_input:monitor_FR
  |-> easycamilla-capture:input_FR
easycamilla-playback:output_FL
  |-> speaker:playback_FL
speaker:playback_FL
  |<- easycamilla-playback:output_FL
easycamilla-playback:output_FR
  |-> speaker:playback_FR
`

func TestCheckLinks(t *testing.T) {
	w := (&Route{Output: "speaker"}).wanted()
	if err := checkLinks(good, w); err != nil {
		t.Fatal(err)
	}
	if err := checkLinks(good+"easycamilla-playback:output_FL\n  |-> parec:input_FL\n", w); err != nil {
		t.Errorf("a level meter must be allowed: %v", err)
	}
	for name, out := range map[string]string{
		"missing":  strings.Replace(good, "input_FR", "input_FL", 1),
		"feedback": good + "speaker:monitor_FL\n  |-> easycamilla-capture:input_FL\n",
		"effects":  good + "easyeffects_sink:playback_FL\n  |<- easycamilla-playback:output_FL\n",
	} {
		if checkLinks(out, w) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFallbacksPreferConnectedDevices(t *testing.T) {
	got := fallbacks(map[string]sink{InputSink: {}, "effects": {connected: true}, "hdmi": {hardware: true}, "speaker": {hardware: true, connected: true}})
	if want := []string{"speaker", "hdmi", "effects"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
