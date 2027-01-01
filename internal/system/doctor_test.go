package system

import "testing"

func TestFamily(t *testing.T) {
	for text, want := range map[string]string{
		"ID=debian\n": "debian", "NAME=x\nID=linuxmint\nID_LIKE=\"ubuntu debian\"\n": "debian", "ID=ubuntu": "debian",
		"ID=nobara\nID_LIKE=\"rhel centos fedora\"": "fedora", "ID=cachyos\nID_LIKE=arch": "arch", "ID=nixos": "", "": "",
	} {
		if got := family(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestRecent(t *testing.T) {
	for v, want := range map[string]bool{"CamillaDSP 4.1.3 (05e9cfc)": true, "CamillaDSP 4.10.0": true, "CamillaDSP 4.0.1": false, "CamillaDSP 3.0.1": false, "CamillaDSP 5.0.0": false, "x": false} {
		if recent(v) != want {
			t.Errorf("%s: want %v", v, want)
		}
	}
}

func TestStereo(t *testing.T) {
	if !stereo("dac:playback_FL\ndac:playback_FR\n", "dac") || stereo("dac:playback_AUX0\ndac:playback_AUX1\nhdmi:playback_FL\nhdmi:playback_FR\n", "dac") {
		t.Error("wrong")
	}
}
