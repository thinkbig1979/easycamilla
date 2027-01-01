package system

import (
	"strings"
	"testing"
)

// pactl 16 warns on stderr about a name such as "Anna’s AirPods".
func TestWarningsOfPactlAreNotPartOfTheList(t *testing.T) {
	a := newAudio(t)
	a.sink("speaker", 50, false)
	a.change(func(f *fakeAudio) { f.Noise = "Invalid non-ASCII character: 0xffffffe2\n" })
	if all, err := sinks(); err != nil || len(all) != 1 {
		t.Errorf("got %v, %v", all, err)
	}
	// An error still says what pactl said, and a link that exists is fine.
	if _, err := Muted("gone"); err == nil || !contains(err, "No such entity") {
		t.Errorf("got %v", err)
	}
	if err := link("a", "b"); err != nil {
		t.Errorf("a link that exists already: %v", err)
	}
}

func contains(err error, text string) bool { return err != nil && strings.Contains(err.Error(), text) }
