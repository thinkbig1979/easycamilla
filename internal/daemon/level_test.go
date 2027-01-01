package daemon

import (
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easycamilla/internal/analysis"
	"easycamilla/internal/fakeaudio"
	"easycamilla/internal/generator"
	"easycamilla/internal/importer"
	"easycamilla/internal/session"
)

// at is a loaded profile with this level, of which part is headroom.
func at(ref Ref, level float64) *loaded {
	return &loaded{ref: ref, profile: &importer.Profile{Name: ref.ID}, analysis: analysis.Result{Trim: level / 3, Attenuation: level * 2 / 3}}
}

func (d *daemon) reread(t *testing.T) *daemon {
	t.Helper()
	n := &daemon{dirs: d.dirs, lib: d.lib, settings: d.settings}
	if err := readJSON(d.dirs.saved(), &n.saved); err != nil {
		t.Fatal(err)
	}
	return n
}

// In any order of starts, sample rates, applies and crashes, an automatic start
// is never more than 1 dB louder than the softest sound since the user last
// chose a profile: there was nobody to ask.
func TestAutomaticStartsAreNeverLouder(t *testing.T) {
	fakeaudio.New(t)
	seed := uint64(time.Now().UnixNano())
	r := rand.New(rand.NewPCG(seed, 1))
	first := newDaemon(t)
	type crash struct{}
	held, crashes := 0, 0
	for range 200 {
		d := &daemon{dirs: first.dirs, lib: first.lib, settings: first.settings}
		_ = os.Remove(d.dirs.saved()) // of the round before
		// The level of two profiles at four sample rates. Some are close together.
		var natural [2][4]float64
		for p := range natural {
			for i := range natural[p] {
				if natural[p][i] = -30 * r.Float64(); i > 0 && r.IntN(2) == 0 {
					natural[p][i] = natural[p][i-1] + 1.8*r.Float64() - .9
				}
			}
		}
		refs := []Ref{{"a", 1}, {"b", 1}}
		limit, played := math.Inf(1), math.Inf(1)
		var log []string
		// play is use without the sound system. stop: 1 before the sound, 2 after it.
		play := func(next *loaded, auto bool, stop int) (crashed bool) {
			defer func() {
				if v := recover(); v != nil {
					if _, ok := v.(crash); !ok {
						panic(v)
					}
					crashed = true
				}
			}()
			if err := d.play(next, auto, func() error {
				if stop == 1 {
					panic(crash{})
				}
				if stop == 3 {
					return errors.New("no sound")
				}
				played = next.level()
				if stop == 2 {
					panic(crash{})
				}
				return nil
			}); err != nil && stop != 3 {
				t.Fatal(err)
			}
			return false
		}
		for range 30 {
			rate, stop := r.IntN(4), max(0, r.IntN(9)-5)
			if d.saved.Active == nil || r.IntN(3) == 0 { // the user applies one
				p, before := r.IntN(2), played
				played = math.Inf(1)
				crashed := play(at(refs[p], natural[p][rate]), false, stop)
				if played < math.Inf(1) {
					if limit = played; crashed { // what came before counts too
						limit = min(before, played)
					}
				} else {
					played = before
				}
				log = append(log, "apply")
				if crashed {
					crashes++
					d = d.reread(t)
				}
				continue
			}
			d = d.reread(t) // login
			p := 0
			if *d.saved.Active == refs[1] {
				p = 1
			}
			next := at(*d.saved.Active, natural[p][rate])
			d.hold(next)
			if next.held > 0 {
				held++
			}
			before := played
			played = math.Inf(-1)
			if play(next, true, stop) {
				crashes++
				d = d.reread(t)
			}
			log = append(log, "login")
			if played > limit+tolerance+1e-9 {
				t.Fatalf("seed %d, %v: %.2f dB, and the limit is %.2f", seed, log, played, limit)
			}
			if math.IsInf(played, -1) {
				played = before
			}
			limit = min(limit, played)
		}
	}
	if held < 100 || crashes < 100 {
		t.Errorf("the test does not test: held %d times, %d crashes", held, crashes)
	}
}

// The hold counts wherever a level counts.
func TestHoldCountsEverywhere(t *testing.T) {
	fakeaudio.New(t)
	d := newDaemon(t)
	level := -20.
	d.saved.Active, d.saved.Level = &Ref{"medium", 1}, &level
	next, err := load(d.lib, Ref{"medium", 1}, 48000) // -6 dB
	if err != nil {
		t.Fatal(err)
	}
	natural := next.analysis
	d.hold(next)
	if math.Abs(next.level()+20) > 1e-9 || math.Abs(next.held-13.98) > .01 {
		t.Fatalf("%v, held %v", next.level(), next.held)
	}
	d.active = next
	if s := d.status(); math.Abs(s.Louder-20) > 1e-9 || math.Abs(s.Held-13.98) > .01 {
		t.Errorf("status: %+v", s)
	}
	for name, o := range map[string]generator.Options{"matched": {}, "not matched": {NoMatch: true}, "offset": {BypassOffset: 3}} {
		// Both paths go down by the same.
		if a, b := generator.BypassGain(natural, o), generator.BypassGain(next.analysis, o); math.Abs(a-b) > 1e-9 {
			t.Errorf("%s: the bypass path moves against the filters, %v and %v", name, a, b)
		}
	}
	config, err := generator.Config(next.profile, next.analysis, generator.Options{RampMs: 40, ChunkSize: 1024})
	if err != nil || !strings.Contains(string(config), `"gain": -13.97`) {
		t.Errorf("the headroom in the configuration: %s, %v", config, err)
	}
	if askOff(-d.active.level(), 0, nil).Louder.Sound != -next.level() {
		t.Error("off")
	}
	// The user applies it: a question with the real figure.
	d.sess = &session.Session{}
	again, _ := load(d.lib, Ref{"medium", 1}, 48000)
	if r, err := d.use(again, nil, false); err != nil || !strings.Contains(r.Confirm, "medium will be about 14 dB louder than now") || math.Abs(r.Louder.Sound-13.98) > .01 {
		t.Errorf("%+v, %v", r, err)
	}
}

// Without running filters, a start by hand compares with what they played last.
func TestStartByHandComparesWithTheLastLevel(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, false)
	d := newDaemon(t)
	use := func() Response {
		t.Helper()
		next, err := load(d.lib, Ref{"medium", 1}, 48000) // -6 dB
		if err != nil {
			t.Fatal(err)
		}
		r, _ := d.use(next, nil, false)
		return r
	}
	asks := func(when string) {
		t.Helper()
		if r := use(); !strings.Contains(r.Confirm, "medium is about 14 dB louder than the filters were the last time") || math.Abs(r.Louder.Sound-13.98) > .01 {
			t.Errorf("%s: %+v", when, r)
		}
	}
	level := -20.
	d.saved.Active, d.saved.Level = &Ref{"soft", 1}, &level
	asks("the filters are off")
	d.starting = time.Now()
	asks("an automatic start waits")
	// Nobody heard anything louder, so this changes nothing.
	if r, err := d.off(nil, false); err != nil || r.Confirm != "" || !d.saved.Off || !d.starting.IsZero() {
		t.Fatalf("off while it waits: %+v, %v", r, err)
	}
	asks("turned off while it waited")
	d = d.reread(t)
	asks("and in the next process")
	// The user agreed to the original sound, and heard it.
	d.saved.Level = new(float64)
	if r := use(); r.Confirm != "" {
		t.Errorf("after the original sound: %q", r.Confirm)
	}
	d.saved.Active, d.saved.Level = nil, nil
	if r := use(); r.Confirm != "" {
		t.Errorf("the first profile: %q", r.Confirm)
	}
}

// Only if the user agreed to the louder original sound, and got it.
func TestOffThatWasHeard(t *testing.T) {
	question := askOff(20, 0, nil)
	for name, c := range map[string]struct {
		question Response
		loud     bool
		muted    string
		err      error
		want     bool
	}{
		"confirmed":           {question, true, "", nil, true},
		"not louder":          {askOff(.5, 0, nil), true, "", nil, false},
		"a softer output":     {askOff(10, -18, nil), true, "", nil, false},
		"quiet, or not known": {question, false, "", nil, false},
		"muted":               {question, true, "speaker", nil, false},
		"failed":              {question, true, "", os.ErrDeadlineExceeded, false},
	} {
		if got := heardOriginal(c.question, c.loud, c.muted, c.err); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// An automatic start uses the hold, and does not start if it cannot know it.
func TestAutomaticStartHolds(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, false)
	d := newDaemon(t)
	level := -20.
	d.saved.Active, d.saved.Level = &Ref{"medium", 1}, &level
	next, err := load(d.lib, Ref{"medium", 1}, 48000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.use(next, nil, true); err == nil || math.Abs(next.level()+20) > 1e-9 || math.Abs(next.held-13.98) > .01 {
		t.Errorf("level %v, held %v, %v", next.level(), next.held, err)
	}
	// Filters for 96 kHz are there, but those of the import cannot be read, and
	// the state has no level.
	a.Change(func(s *fakeaudio.State) { s.Rate = 96000 })
	if _, err := load(d.lib, Ref{"medium", 1}, 0); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d.dirs.Profiles(), "medium", "profile.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), `"file": "x.yml"`, `"file": "gone.yml"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(d.lib, Ref{"medium", 1}, 0); err != nil {
		t.Fatalf("control: the filters for 96 kHz: %v", err)
	}
	d.saved.Level, d.starting = nil, time.Now().Add(-time.Hour)
	if d.startOnce(); !strings.Contains(d.saved.Problem, "not known how loud") {
		t.Errorf("%q", d.saved.Problem)
	}
}

// Version 0.1.0 stored no level, and could only play at the rate of the import.
func TestStateWithoutALevel(t *testing.T) {
	a := fakeaudio.New(t)
	a.Sink("speaker", 50, false)
	d := newDaemon(t)
	path := filepath.Join(t.TempDir(), "up.txt")
	if err := os.WriteFile(path, []byte("GraphicEQ: 20 0; 23900 0; 30000 30; 48000 30\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.lib.Import(importer.Source{Paths: []string{path}, Rate: 96000}, "up"); err != nil {
		t.Fatal(err)
	}
	a.Change(func(s *fakeaudio.State) { s.Rate = 48000 })
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saved.Active = &Ref{"up", 1}
	next, err := d.loadAside(*d.saved.Active)
	if err != nil || d.saved.Level == nil || math.Abs(*d.saved.Level+30) > .2 {
		t.Fatalf("%v, %v", d.saved.Level, err)
	}
	if d.hold(next); math.Abs(next.held-30) > 1 || next.profile.Rate != 48000 {
		t.Errorf("held %v at %d Hz", next.held, next.profile.Rate)
	}
	// The last profile is gone: another one can still be applied.
	d.saved.Active, d.saved.Level = &Ref{"gone", 1}, nil
	if _, err := d.loadAside(Ref{"soft", 1}); err != nil || d.saved.Level != nil {
		t.Errorf("%v, %v", d.saved.Level, err)
	}
}
