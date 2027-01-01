// Package system sets up the PipeWire route and puts the original back:
// player -> virtual sink -> CamillaDSP -> output device.
package system

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"easycamilla/internal/atomicfile"
	"easycamilla/internal/generator"
)

const mutedFile = "muted-output"

const InputSink = "easycamilla_input"

var ports = []string{"FL", "FR"}

// run returns what a command prints on stdout. Messages on stderr are only in
// the error: pactl warns there about a name with an accent, and still succeeds.
func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=") // we read the English output
	var out, message strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &message
	err := cmd.Run()
	s := strings.TrimSpace(out.String())
	if err != nil {
		text := strings.TrimSpace(message.String() + "\n" + s)
		return s, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, text)
	}
	return s, nil
}

func DefaultSink() (string, error) { return run("pactl", "get-default-sink") }

type sink struct {
	index     int // another one after the device was away
	hardware  bool
	asleep    bool // see awake
	connected bool // false only if the device reports that nothing is plugged in
	mute      bool
	// Names for people: of the device, and of its connector, such as Speaker.
	description, port string
	channels          int // 0: not known
	level             level
	once              bool // its volume does not change what its monitor gives
}

// sinks lists the output devices by name.
func sinks() (map[string]sink, error) {
	out, err := run("pactl", "--format=json", "list", "sinks")
	if err != nil {
		return nil, err
	}
	var list []struct {
		Index       int      `json:"index"`
		Name        string   `json:"name"`
		State       string   `json:"state"`
		Description string   `json:"description"`
		Mute        bool     `json:"mute"`
		Flags       []string `json:"flags"`
		ChannelMap  string   `json:"channel_map"`
		Volume      map[string]struct {
			Value int `json:"value"`
		} `json:"volume"`
		Properties map[string]any `json:"properties"`
		ActivePort string         `json:"active_port"`
		Ports      []struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			Availability string `json:"availability"`
		} `json:"ports"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("cannot read the list of outputs: %w", err)
	}
	m := map[string]sink{}
	for _, s := range list {
		if s.Description == "(null)" { // pactl 16, for a name with an accent
			s.Description = ""
		}
		info := sink{index: s.Index, asleep: s.State == "SUSPENDED", hardware: slices.Contains(s.Flags, "HARDWARE"), connected: true, mute: s.Mute, description: s.Description,
			once: s.Properties["monitor.channel-volumes"] == "false"}
		if s.ChannelMap != "" {
			names := strings.Split(s.ChannelMap, ",")
			info.channels = len(names)
			for _, n := range names {
				if v, ok := s.Volume[n]; ok {
					info.level.volume = append(info.level.volume, v.Value)
				}
			}
			info.level.mute = s.Mute
		}
		for _, p := range s.Ports {
			if p.Name == s.ActivePort {
				info.port, info.connected = p.Description, p.Availability != "not available"
			}
		}
		m[s.Name] = info
	}
	return m, nil
}

// plays reports whether a player that is not paused uses an output. Our own
// sounds do not count, see awake and TestTone.
func plays(index int) (bool, error) {
	out, err := run("pactl", "--format=json", "list", "sink-inputs")
	if err != nil {
		return false, err
	}
	var list []struct {
		Sink       int  `json:"sink"`
		Corked     bool `json:"corked"`
		Properties struct {
			App string `json:"application.name"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return false, fmt.Errorf("cannot read the list of players: %w", err)
	}
	for _, s := range list {
		if s.Sink == index && !s.Corked && s.Properties.App != appName {
			return true, nil
		}
	}
	return false, nil
}

const appName = "EasyCamilla" // of our own sounds

// fallbacks lists outputs to use when the original one is gone, best first.
func fallbacks(all map[string]sink) []string {
	var names []string
	for name := range all {
		if name != InputSink {
			names = append(names, name)
		}
	}
	rank := func(n string) int {
		switch s := all[n]; {
		case s.hardware && s.connected:
			return 0
		case s.hardware:
			return 1
		}
		return 2
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(rank(a)-rank(b), cmp.Compare(a, b)) })
	return names
}

// Muted reports whether a sink is muted.
func Muted(sink string) (bool, error) {
	out, err := run("pactl", "get-sink-mute", sink)
	if err != nil {
		return false, err
	}
	switch {
	case strings.HasSuffix(out, "yes"):
		return true, nil
	case strings.HasSuffix(out, "no"):
		return false, nil
	}
	return false, fmt.Errorf("cannot read the mute of %s: %s", sink, out)
}

var rateLine = regexp.MustCompile(`key:'clock\.(rate|force-rate)' value:'(\d+)'`)

// GraphRate is the sample rate PipeWire runs at.
func GraphRate() (int, error) {
	out, err := run("pw-metadata", "-n", "settings", "0")
	if err != nil {
		return 0, err
	}
	rate := 0
	for _, m := range rateLine.FindAllStringSubmatch(out, -1) {
		if v, _ := strconv.Atoi(m[2]); v != 0 && (rate == 0 || m[1] == "force-rate") {
			rate = v
		}
	}
	if rate == 0 {
		return 0, errors.New("cannot read the PipeWire sample rate")
	}
	return rate, nil
}

// Route is the saved state needed to undo the routing, also after a crash.
type Route struct {
	Previous string `json:"previous_default_sink"`
	Output   string `json:"output"`
	Dir      string `json:"-"` // for files of this run, overwritten by the next
	lock     *os.File
	synced   level     // of the virtual sink and the output, when they were last the same
	index    int       // of the output at that time
	since    time.Time // the output returned with that index; zero: it was never away
}

func (r *Route) save() error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(r.Dir, "route.json"), b)
}

// StateDir holds what is needed to recover, it survives a reboot.
func StateDir() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "state")
	}
	dir = filepath.Join(dir, "easycamilla")
	return dir, os.MkdirAll(dir, 0o755)
}

func lock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("easycamilla is already running")
	}
	return f, nil
}

// Restore undoes what an interrupted run left behind. The output ends up muted
// if players had to be moved.
func Restore() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	f, err := lock(dir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return undo(dir, true, false)
}

var volumeValue = regexp.MustCompile(`: (\d+) /`)

// volumes returns the volume per channel, 65536 is 100%.
func volumes(sink string) ([]int, error) {
	out, err := run("pactl", "get-sink-volume", sink)
	if err != nil {
		return nil, err
	}
	var v []int
	for _, m := range volumeValue.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.Atoi(m[1])
		v = append(v, n)
	}
	if len(v) == 0 {
		return nil, fmt.Errorf("cannot read the volume of %s: %s", sink, out)
	}
	return v, nil
}

// eventually polls for a change to take effect.
func eventually(ok func() bool) bool {
	for range 10 {
		if ok() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// level is the volume per channel, 65536 is 100%, and the mute of a sink.
type level struct {
	volume []int
	mute   bool
}

func (a level) equal(b level) bool { return a.mute == b.mute && slices.Equal(a.volume, b.volume) }

// quietest is the rule for a device that takes over the sound: the lowest
// volume of both, and muted if either one is. So nothing gets louder, and no
// mute is undone, without a choice of the user. Each channel counts by itself,
// so that the balance does not get lost.
func quietest(device, before level) level {
	l := level{mute: device.mute || before.mute}
	for i, v := range device.volume {
		if len(before.volume) == len(device.volume) {
			l.volume = append(l.volume, min(v, before.volume[i]))
		} else {
			l.volume = append(l.volume, min(v, slices.Min(before.volume)))
		}
	}
	return l
}

func readLevel(sink string) (l level, err error) {
	if l.volume, err = volumes(sink); err == nil {
		l.mute, err = Muted(sink)
	}
	return l, err
}

// setLevel sets the volume and mute of a sink, and checks the result.
func setLevel(sink string, l level) error {
	return awake(sink, func() error {
		// Mute first, unmute last, so that nothing is heard at the wrong volume.
		if l.mute {
			if err := setMute(sink, true); err != nil {
				return err
			}
		}
		args := []string{"set-sink-volume", sink}
		for _, v := range l.volume {
			args = append(args, strconv.Itoa(v))
		}
		before, err := volumes(sink)
		if err != nil {
			return err
		}
		if _, err := run("pactl", args...); err != nil {
			return err
		}
		var now []int
		if !eventually(func() bool {
			now, err = volumes(sink)
			// A device may round the volume.
			return err == nil && slices.EqualFunc(now, l.volume, func(a, b int) bool { return a-b <= 700 && b-a <= 700 })
		}) && (err != nil || slices.Equal(now, before) || slices.Max(now) > slices.Max(l.volume)) {
			// A device with large steps takes a softer one, that is fine.
			return fmt.Errorf("the volume of %s could not be set", sink)
		}
		if !l.mute {
			return setMute(sink, false)
		}
		return nil
	})
}

func setMute(sink string, mute bool) error {
	value := map[bool]string{true: "1", false: "0"}[mute]
	if _, err := run("pactl", "set-sink-mute", sink, value); err != nil {
		return err
	}
	if !eventually(func() bool { m, err := Muted(sink); return err == nil && m == mute }) {
		return fmt.Errorf("the mute of %s could not be changed", sink)
	}
	return nil
}

// awake runs f while the sink is awake. PipeWire ignores changes of volume
// and mute on a sleeping sink, without an error. Playing silence wakes it.
func awake(sink string, f func() error) error {
	state := func() string {
		out, _ := run("pactl", "list", "short", "sinks")
		for line := range strings.Lines(out) {
			if w := strings.Fields(line); len(w) > 2 && w[1] == sink {
				return w[len(w)-1]
			}
		}
		return ""
	}
	if state() == "SUSPENDED" {
		cmd := exec.Command("pacat", "--playback", "--device="+sink, "--latency-msec=50", "--client-name="+appName, "/dev/zero")
		if err := cmd.Start(); err != nil {
			return err
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
		eventually(func() bool { return state() == "RUNNING" })
	}
	return f()
}

// SyncVolume keeps the volume and mute of the virtual sink and the output the
// same. The volume keys act on the virtual sink, which does not change the
// sound itself. So the volume of the user is always on the device, and it
// stays there whatever happens to us.
func (r *Route) SyncVolume() error {
	all, err := sinks()
	if err != nil {
		return err
	}
	for _, name := range []string{InputSink, r.Output} {
		if len(all[name].level.volume) == 0 {
			return fmt.Errorf("cannot read the volume of %s", name)
		}
	}
	r.seen(all[r.Output].index)
	virtual, device := all[InputSink].level, all[r.Output].level
	if virtual.equal(device) {
		return r.settle(device)
	}
	// The one that changed since the last time is what the user set.
	if r.synced.volume != nil && !virtual.equal(r.synced) {
		if err := setLevel(r.Output, virtual); err != nil {
			return err // synced stays as it was, so the next round tries again
		}
		return r.settle(virtual)
	}
	// Or the device was away, and sets its own volume now.
	if time.Since(r.since) < ownVolume {
		return r.Returned()
	}
	if err := setLevel(InputSink, device); err != nil {
		return err
	}
	return r.settle(device)
}

// ownVolume is how long after its return a change of volume on the device is
// that of the device, and not of the user. It can only make the sound softer.
const ownVolume = 2 * time.Second

// seen notices by its index that the output was away.
func (r *Route) seen(index int) {
	if index != r.index {
		r.index, r.since = index, time.Now()
	}
}

// Returned gives a device that was away the volume from before, or its own if
// that is lower. Call it before the engine plays on the device again.
func (r *Route) Returned() error {
	now, err := readLevel(InputSink) // also what the volume keys did meanwhile
	if err != nil {
		return err
	}
	return r.take(now)
}

// take gives the output, which takes over the sound, the quietest of both levels,
// and the virtual sink the same.
func (r *Route) take(before level) error {
	all, err := sinks()
	if err != nil {
		return err
	}
	r.seen(all[r.Output].index)
	device, err := ownLevel(r.Dir, r.Output)
	if err != nil {
		return err
	}
	device = quietest(device, before)
	if err := setLevel(r.Output, device); err != nil {
		return err
	}
	forget(r.Dir, r.Output)
	if err := setLevel(InputSink, device); err != nil {
		return err
	}
	return r.settle(device)
}

// settle remembers the level that the virtual sink and the output now share.
// The file is for an automatic start, see Activate.
func (r *Route) settle(l level) error {
	if r.synced.equal(l) {
		return nil
	}
	r.synced = l
	b, err := json.Marshal(lastLevel{r.Output, l.volume, l.mute})
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(r.Dir, lastFile), b)
}

const lastFile = "last-volume.json"

// lastLevel is what the user had set for an output with the filters on.
type lastLevel struct {
	Output string `json:"output"`
	Volume []int  `json:"volume"`
	Mute   bool   `json:"mute"`
}

// Outputs that we muted are in a file, one name per line, so that only those
// are unmuted again. ours changes that list while no other process does.
// Outputs that are seen unmuted are dropped first: the user has decided, and a
// later mute is theirs.
func ours(dir string, change func(names []string) ([]string, error)) error {
	l, err := os.OpenFile(filepath.Join(dir, mutedFile+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	file := filepath.Join(dir, mutedFile)
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	before := strings.Fields(string(b))
	names := slices.DeleteFunc(slices.Clone(before), func(n string) bool { m, err := Muted(n); return err == nil && !m })
	names, err = change(names)
	switch {
	case slices.Equal(before, names):
	case len(names) == 0:
		err = errors.Join(err, os.Remove(file))
	default:
		err = errors.Join(err, atomicfile.Write(file, []byte(strings.Join(names, "\n"))))
	}
	return err
}

// safeMute mutes an output before players reach it. If the user had not muted
// it, Activate may undo it.
func safeMute(dir, name string) error {
	return ours(dir, func(names []string) ([]string, error) { return muteIn(names, name) })
}

func muteIn(names []string, name string) ([]string, error) {
	before, err := Muted(name)
	if err != nil || before {
		return names, err
	}
	if err := awake(name, func() error { return setMute(name, true) }); err != nil {
		return names, err
	}
	return append(names, name), nil
}

// mutedByUs lists the outputs that safeMute muted, and that still are.
func mutedByUs(dir string) (names []string) {
	_ = ours(dir, func(n []string) ([]string, error) { names = n; return n, nil })
	return names
}

// forget makes the mute of an output that of the user.
func forget(dir, name string) {
	_ = ours(dir, func(n []string) ([]string, error) {
		return slices.DeleteFunc(slices.Clone(n), func(x string) bool { return x == name }), nil
	})
}

// ownLevel is the level of an output as the user left it, without our mute.
func ownLevel(dir, name string) (level, error) {
	byUs := slices.Contains(mutedByUs(dir), name)
	l, err := readLevel(name)
	l.mute = l.mute && !byUs
	return l, err
}

// CheckMuted forgets our mute if the user has unmuted the output. Call it
// regularly while the filters are off.
func CheckMuted() {
	if dir, err := StateDir(); err == nil {
		mutedByUs(dir)
	}
}

// undo moves players back and removes the virtual sink. With mute, the output
// is muted first, because sound without the filters can be much louder; if
// that fails, players stay on the silent virtual sink. live means that we
// lost the virtual sink while it was in use. It returns the output that
// players now use, if that is muted.
func undo(dir string, mute, live bool) (muted string, err error) {
	file := filepath.Join(dir, "route.json")
	var r Route
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &r) // damaged: Previous stays empty, handled below
	}
	all, err := sinks()
	if err != nil {
		return "", err
	}
	now, err := DefaultSink()
	if err != nil {
		return "", err
	}
	_, exists := all[InputSink]
	switch {
	case exists && now == InputSink: // else respect the choice of the user
		try := []string{r.Previous}
		if _, ok := all[r.Previous]; !ok {
			// Unplugged, or unknown. Choose an output and mute it, or PipeWire
			// picks one at any volume.
			try, mute = fallbacks(all), true
		}
		err := errors.New("no output device found")
		for _, name := range try {
			if err = nil; mute {
				err = safeMute(dir, name)
			}
			if err == nil {
				now = name
				break
			}
		}
		if err != nil {
			return "", err
		}
		if _, err := run("pactl", "set-default-sink", now); err != nil {
			return "", err
		}
	case !exists && live:
		// PipeWire has already moved the players.
		if err := safeMute(dir, now); err != nil {
			return "", err
		}
	}
	if m, err := Muted(now); err == nil && m {
		muted = now
	}
	out, err := run("pactl", "list", "short", "modules")
	if err != nil {
		return muted, err
	}
	for line := range strings.Lines(out) {
		if strings.Contains(line, "sink_name="+InputSink+" ") {
			if _, err := run("pactl", "unload-module", strings.Fields(line)[0]); err != nil {
				return muted, err
			}
		}
	}
	if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
		return muted, err
	}
	return muted, nil
}

// Prepare creates the virtual sink. Players are not moved until Activate.
func Prepare(output string, rate int, allowVirtual bool) (*Route, error) {
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	f, err := lock(dir)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Route, error) { f.Close(); return nil, err }
	all, err := sinks()
	if err != nil {
		return fail(err)
	}
	if _, stale := all[InputSink]; stale {
		// The previous run was killed. Players are on its silent sink.
		if _, err := undo(dir, true, false); err != nil {
			return fail(err)
		}
	}
	r := &Route{Output: output, Dir: dir, lock: f}
	if r.Previous, err = DefaultSink(); err != nil {
		return fail(err)
	}
	if r.Output == "" {
		r.Output = r.Previous
	}
	out, ok := all[r.Output]
	if !ok {
		return fail(fmt.Errorf("output %q: %w", r.Output, ErrNoOutput))
	}
	if !out.hardware && !allowVirtual {
		return fail(fmt.Errorf("output %q is not a real device. It may send the sound back and cause feedback; choose another output", r.Output))
	}
	if out.channels > 0 && out.channels != len(ports) {
		return fail(tooMany(label(all, r.Output, out), out.channels))
	}
	if err := r.save(); err != nil {
		return fail(err)
	}
	// Without monitor.channel-volumes, its volume does not change the sound:
	// SyncVolume applies it to the device. PipeWire turns that on by default,
	// and then the volume would count twice.
	if _, err := run("pactl", "load-module", "module-null-sink", "sink_name="+InputSink,
		fmt.Sprintf("rate=%d", rate), "channels=2", "channel_map=front-left,front-right",
		`sink_properties=device.description="EasyCamilla" monitor.channel-volumes=false`); err != nil {
		_, e := r.Close(true, false)
		return nil, errors.Join(err, e)
	}
	if !eventually(func() bool { all, err = sinks(); _, ok := all[InputSink]; return err == nil && ok }) || !all[InputSink].once {
		_, e := r.Close(true, false)
		return nil, errors.Join(errors.New("PipeWire would apply the volume twice, so the filters do not start"), err, e)
	}
	return r, nil
}

func (r *Route) wanted() [][2]string {
	var w [][2]string
	for _, p := range ports {
		w = append(w, [2]string{InputSink + ":monitor_" + p, generator.CaptureNode + ":input_" + p})
	}
	for _, p := range ports {
		w = append(w, [2]string{generator.PlaybackNode + ":output_" + p, r.Output + ":playback_" + p})
	}
	return w
}

// Connect links the engine, and waits for its ports to appear. The output is
// linked later than the input by the given buffer time: CamillaDSP's PipeWire
// backend starts with an empty playback buffer, so without this head start one
// late block is an audible gap.
func (r *Route) Connect(buffer time.Duration) error {
	deadline := time.Now().Add(5 * time.Second)
	for i, l := range r.wanted() {
		if i == len(ports) {
			time.Sleep(buffer)
		}
		for {
			err := link(l[0], l[1])
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return err
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return r.Check()
}

// link connects two ports. It is fine if they are connected already.
func link(from, to string) error {
	_, err := run("pw-link", from, to)
	if err != nil && strings.Contains(err.Error(), "File exists") {
		return nil
	}
	return err
}

// Check confirms that the engine has exactly the intended connections. Extra
// ones could mean feedback, or another effect in the signal path.
func (r *Route) Check() error {
	out, err := run("pw-link", "-l")
	if err != nil {
		return err
	}
	return checkLinks(out, r.wanted())
}

func checkLinks(out string, wanted [][2]string) error {
	found := map[[2]string]bool{}
	port := ""
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if to, ok := strings.CutPrefix(line, "|-> "); ok {
			found[[2]string{port, to}] = true
		} else if from, ok := strings.CutPrefix(line, "|<- "); ok {
			found[[2]string{from, port}] = true
		} else {
			port = line
		}
	}
	for _, w := range wanted {
		if !found[w] {
			return fmt.Errorf("connection missing: %s -> %s", w[0], w[1])
		}
		delete(found, w)
	}
	for l := range found {
		// Recorders, such as level meters, may listen to the engine's output.
		if strings.HasPrefix(l[1], generator.CaptureNode+":") ||
			strings.HasPrefix(l[0], generator.PlaybackNode+":") && strings.Contains(l[1], ":playback_") {
			return fmt.Errorf("unexpected connection: %s -> %s", l[0], l[1])
		}
	}
	return nil
}

// ErrNoOutput means that the output device is not connected.
var ErrNoOutput = errors.New("the output is not connected")

// Lost reports whether the virtual sink is gone, as after a restart of
// PipeWire. Players are then on a real output, without the filters.
func (r *Route) Lost() (bool, error) {
	all, err := sinks()
	_, ok := all[InputSink]
	return err == nil && !ok, err
}

// OutputPresent reports whether the output device exists.
func (r *Route) OutputPresent() (bool, error) { return Present(r.Output) }

// Present reports whether an output device exists.
func Present(name string) (bool, error) {
	all, err := sinks()
	_, ok := all[name]
	return ok, err
}

// Activate sends players to the virtual sink. Outputs that we muted for safety
// are unmuted again; a mute of the user stays. If the output is not the one
// that players are on, it takes the quietest of both.
//
// At an automatic start, such as after login, that other output only counts if
// the user hears it, or has muted music that plays there: otherwise a laptop
// speaker that is always soft or muted would do the same to a good DAC at each
// login. The output then keeps what it had the last time with the filters. An
// output without a last time does take the lowest volume.
func (r *Route) Activate(auto bool) error {
	device, err := ownLevel(r.Dir, r.Output)
	if err != nil {
		return err
	}
	all, err := sinks()
	if err != nil {
		return err
	}
	var last lastLevel
	if b, err := os.ReadFile(filepath.Join(r.Dir, lastFile)); err == nil {
		_ = json.Unmarshal(b, &last) // damaged: no volume is known
	}
	target := device
	known := last.Output == r.Output && len(last.Volume) > 0
	if auto && known {
		target = quietest(target, level{last.Volume, last.Mute})
	} else if auto && last.Output == "" {
		// The filters were on, but no volume was saved: that was version 0.1.0,
		// which applied the volume twice. Keep the sound that the user heard.
		heard := level{mute: target.mute}
		for _, v := range target.volume {
			heard.volume = append(heard.volume, int(int64(v)*int64(v)/65536))
		}
		target = quietest(target, heard)
		// Saved before the device changes: another attempt must not do this again.
		b, err := json.Marshal(lastLevel{r.Output, target.volume, target.mute})
		if err != nil {
			return err
		}
		if err := atomicfile.Write(filepath.Join(r.Dir, lastFile), b); err != nil {
			return err
		}
	}
	if other, ok := all[r.Previous]; ok && r.Previous != r.Output {
		previous, err := ownLevel(r.Dir, r.Previous)
		if err != nil {
			return err
		}
		heard := true
		if auto {
			if heard, err = plays(other.index); err != nil {
				return err
			}
			heard = heard && !slices.Contains(mutedByUs(r.Dir), r.Previous)
		}
		if heard {
			target = quietest(target, previous)
		} else if !known {
			target = quietest(target, level{volume: previous.volume})
		}
	}
	if !target.equal(device) {
		// Not unmuted here: players may still use the device without the filters.
		now, err := Muted(r.Output)
		if err != nil {
			return err
		}
		if err := setLevel(r.Output, level{target.volume, target.mute || now}); err != nil {
			return err
		}
	}
	if err := setLevel(InputSink, target); err != nil {
		return err
	}
	if err := ours(r.Dir, func(names []string) ([]string, error) {
		if _, err := run("pactl", "set-default-sink", InputSink); err != nil {
			return names, err
		}
		active.Store(true)
		// From here on, nobody plays directly to the outputs that were muted.
		return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			if name == r.Output && target.mute {
				return true // now a mute of the user
			}
			return awake(name, func() error { return setMute(name, false) }) == nil
		}), nil
	}); err != nil {
		return err
	}
	r.index = all[r.Output].index
	return r.settle(target)
}

// Level is what the volume keys set.
func (r *Route) Level() (level, error) { return readLevel(InputSink) }

// Louder is how much louder the sound gets, in dB, if players go back to the
// device from before. That is another one if the chosen output was not the
// default. It does not count the filters.
func (r *Route) Louder() (float64, error) {
	if r.Previous == r.Output {
		return 0, nil
	}
	all, err := sinks()
	if err != nil {
		return 0, err
	}
	if _, ok := all[r.Previous]; !ok {
		return 0, nil // undo chooses an output and mutes it
	}
	now, err := readLevel(InputSink)
	if err != nil {
		return 0, err
	}
	then, err := readLevel(r.Previous)
	if err != nil || then.mute || now.mute {
		return 0, err // now.mute: Close takes the mute along
	}
	return decibels(slices.Max(then.volume)) - decibels(slices.Max(now.volume)), nil
}

// decibels converts a volume of PulseAudio. 0 is silence, here -180 dB.
func decibels(volume int) float64 { return 60 * math.Log10(max(float64(volume), 65.536)/65536) }

// Close restores the original route. With mute, or if the original output is
// gone, it is muted. It returns the output that players now use, if muted.
func (r *Route) Close(mute, live bool) (string, error) {
	defer r.lock.Close()
	active.Store(false)
	if sink, err := DefaultSink(); !mute && !live && r.Previous != r.Output && (err != nil || sink == InputSink) {
		// A mute of the user goes along to the other device, if players go there.
		if now, err := readLevel(InputSink); err != nil {
			mute = true
		} else if now.mute {
			mute = awake(r.Previous, func() error { return setMute(r.Previous, true) }) != nil
		}
	}
	return undo(r.Dir, mute, live)
}
