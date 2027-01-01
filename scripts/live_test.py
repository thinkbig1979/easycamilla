#!/usr/bin/env python3
"""Live test of easycamilla on PipeWire, without sound: all outputs are virtual
and recorded. Changes the default output for about a minute per part. Uses its
own settings and library, not yours.

Usage: scripts/live_test.py sound|recovery|window|output <Cavern export folder>
Needs numpy, scipy, pyyaml and websockets.
"""
import glob, hashlib, json, os, re, shutil, signal, socket, subprocess as sp, sys, tempfile, time
import numpy as np, yaml
from scipy.io import wavfile
from scipy.signal import butter, fftconvolve, lfilter, sosfilt

RUN = str(os.getpid())  # WirePlumber remembers the volume of sinks by name
FS, OUT, RAW, VIRTUAL = 48000, "cuitest_out" + RUN, "cuitest_raw" + RUN, "easycamilla_input"
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = ROOT + "/bin/easycamilla"
sp.run(["go", "build", "-o", BIN, "./cmd/easycamilla"], cwd=ROOT, check=True)
PART, EXPORT = sys.argv[1], os.path.abspath(sys.argv[2])
TMP = tempfile.mkdtemp(prefix="cui-")
ENV = dict(os.environ, XDG_STATE_HOME=TMP + "/state", XDG_CONFIG_HOME=TMP + "/config", XDG_DATA_HOME=TMP + "/data")
sh = lambda *a: sp.run(a, capture_output=True, text=True).stdout.strip()
db = lambda x: 20 * np.log10(max(float(x), 1e-12))
failed = []

def check(name, ok, detail=""):
    print(("PASS  " if ok else "FAIL  ") + name, detail, flush=True)
    if not ok: failed.append(name)

def cli(*a):
    return sp.run([BIN, *a], capture_output=True, text=True, env=ENV, stdin=sp.DEVNULL)

def call(op, **q):
    s = socket.socket(socket.AF_UNIX); s.connect(TMP + "/state/easycamilla/control.sock")
    s.sendall(json.dumps({"op": op, "version": 2, **q}).encode()); r = b""
    while b := s.recv(65536): r += b
    return json.loads(r)

def wait(what, seconds=8):
    end = time.time() + seconds
    while time.time() < end:
        try:
            if what(): return True
        except (OSError, ValueError): pass
        time.sleep(.05)
    return False

def volume(sink, *set_to):
    if set_to: sh("pactl", "set-sink-volume", sink, f"{set_to[0]}%"); sh("pactl", "set-sink-mute", sink, str(int(set_to[1])))
    return int(sh("pactl", "get-sink-volume", sink).split("%")[0].split()[-1]), sh("pactl", "get-sink-mute", sink).endswith("yes")

def pids(name, mine=None):
    found = [int(p) for p in sh("pgrep", "-x", name).split()]
    return [p for p in found if TMP in open(f"/proc/{p}/environ").read()]

def normalised(folder):
    """A copy of the export whose highest gain is -1.5 dB, so that the levels below hold for any export."""
    d = TMP + "/Test export"; shutil.copytree(folder, d); wavs = glob.glob(d + "/*.wav"); data = [wavfile.read(f) for f in wavs]
    peak = max(abs(np.fft.rfft(x.astype(float), 1 << 19)).max() for _, x in data)
    for f, (rate, x) in zip(wavs, data): wavfile.write(f, rate, (x * 10 ** (-1.5 / 20) / peak).astype("f4"))
    return d

def null_sink(name): return sh("pactl", "load-module", "module-null-sink", "sink_name=" + name, "rate=48000", "channels=2", "sink_properties=monitor.channel-volumes=true")

class Recorder:
    def __init__(self, sink):
        self.f = open(tempfile.mktemp(dir=TMP), "w+b")
        self.p = sp.Popen(["parec", "--latency-msec=60", "-d", sink + ".monitor", "--raw", "--format=float32le", "--rate=48000", "--channels=2"], stdout=self.f)
    def stop(self):
        self.p.terminate(); self.p.wait(); y = np.fromfile(self.f.name, "<f4"); return y[:len(y) // 2 * 2].reshape(-1, 2).astype(float)

def player(x):
    src = tempfile.mktemp(dir=TMP); x.astype("<f4").tofile(src)
    return sp.Popen(["pacat", "-p", "--latency-msec=60", "--raw", "--format=float32le", "--rate=48000", "--channels=2", src])

def play(x, actions=(), sink=OUT):
    r = Recorder(sink); time.sleep(.4); p = player(x); t0 = time.time()
    for t, f in actions: time.sleep(max(0, t0 + t - time.time())); f()
    p.wait(); time.sleep(.4); return r.stop()

def null_db(y, ref):
    n = FS // 2; a = len(ref) // 3; r = ref[a:a + n]
    lag = int(np.argmax(fftconvolve(y[:, 0], r[::-1, 0], "valid"))); e = y[lag:lag + n] - r
    return max(round(float(10 * np.log10((e[:, c] ** 2).mean() / (r[:, c] ** 2).mean() + 1e-20)), 1) for c in (0, 1))

def loudness(y):
    y = y[np.argmax(abs(y[:, 0]) > 1e-4):][:len(pink)]
    z = lfilter([1.53512485958697, -2.69169618940638, 1.19839281085285], [1, -1.69065929318241, .73248077421585], y, axis=0)
    z = lfilter([1, -2, 1], [1, -1.99004745483398, .99007225036621], z, axis=0); return 10 * np.log10((z[FS // 2:-FS // 2] ** 2).mean())

def high(y): return abs(sosfilt(butter(6, 6000, "high", fs=FS, output="sos"), y, axis=0)).max(axis=1)

def variant(name, gain, rate=FS, delay=0):
    """A copy of the export with another gain, sample rate or delay."""
    d = f"{TMP}/{name}"; shutil.copytree(EXPORT, d)
    for f in glob.glob(d + "/*.wav"): wavfile.write(f, rate, np.r_[np.zeros(delay), wavfile.read(f)[1] * gain].astype("f4"))
    return d

def filtered(x, gain=1): return np.stack([fftconvolve(x[:, c], taps[c] * gain)[:len(x)] for c in (0, 1)], 1)

if any(not i["corked"] for i in json.loads(sh("pactl", "--format=json", "list", "sink-inputs"))): sys.exit("something is playing, stop it first")
if VIRTUAL in sh("pactl", "list", "short", "sinks"): sys.exit("easycamilla is running, turn it off first")
ORIGINAL, EXPORT = EXPORT, normalised(EXPORT)
conf = yaml.safe_load(open(glob.glob(glob.escape(EXPORT) + "/*.yml")[0]))
taps = [wavfile.read(os.path.join(EXPORT, conf["filters"][s["names"][0]]["parameters"]["filename"]))[1].astype(float) for s in conf["pipeline"]]
digest = lambda: [hashlib.sha256(open(f, "rb").read()).hexdigest() for f in sorted(glob.glob(glob.escape(ORIGINAL) + "/*"))]
original = digest()
rng = np.random.default_rng(1); n = 3 * FS
f = np.fft.rfftfreq(n, 1 / FS); f[0] = 1
pink = np.stack([np.fft.irfft(np.fft.rfft(rng.standard_normal(n)) * np.where((f > 20) & (f < 20000), 1 / np.sqrt(f), 0), n) for _ in (0, 1)], 1)
pink *= .1 / pink.std()
def tone(secs):
    t = np.arange(int(secs * FS)) / FS
    return ((.25 * np.sin(2 * np.pi * 60 * t) + .15 * np.sin(2 * np.pi * 997 * t)) * np.minimum(1, np.minimum(t, t[-1] - t) * 4))[:, None] * np.ones((1, 2))

before = sh("pactl", "get-default-sink")
real = {l.split()[1]: None for l in sh("pactl", "list", "short", "sinks").splitlines()}
real = {name: volume(name) for name in real}
modules = {OUT: null_sink(OUT), RAW: null_sink(RAW)}
sh("pactl", "set-default-sink", RAW); volume(RAW, 100, False)
os.makedirs(TMP + "/config/easycamilla")
def settings(output): json.dump({"output": output, "allow_virtual": True}, open(TMP + "/config/easycamilla/settings.json", "w"))
settings(OUT)
default = lambda: sh("pactl", "get-default-sink")
status = lambda: call("status")["status"]
running = lambda: status()["state"] == "running"

def sound():
    r = cli("import", EXPORT, "A"); check("import", r.returncode == 0, r.stderr)
    cli("import", variant("b", .5), "B")
    r = cli("apply", "A"); check("apply", r.returncode == 0 and default() == VIRTUAL, r.stderr)
    time.sleep(.3); wet = play(pink); d = null_db(wet, filtered(pink)); check("filtered output equals independent convolution", d < -120, f"{d} dB")
    gain = call("switch")["status"]["bypass_gain"]; time.sleep(.2); dry = play(pink)
    d = null_db(dry, pink * 10 ** (gain / 20)); check("bypass equals the input, apart from level", d < -100, f"{d} dB at {gain:.2f} dB")
    d = loudness(wet) - loudness(dry); check("loudness matches", abs(d) < .5, f"{d:+.2f} dB")
    call("switch")

    secs = 15; y = play(tone(secs), [(1 + i * .13, lambda: call("switch")) for i in range(100)])
    s = int(np.argmax(abs(y[:, 0]) > 1e-3)); body = slice(s + FS // 2, s + int((secs - .5) * FS))
    check("100 switches without clicks", db(high(y)[body].max()) < -70, f"highest {db(high(y)[body].max()):.1f} dBFS")
    time.sleep(1.1); t = status(); check("no dropouts, filters on", t["dropouts"] == 0 and t["path"] == "FILTERS ON" and t["restarts"] == 0, str((t["dropouts"], t["path"])))

    took = []
    def change(*a):
        t0 = time.time(); r = cli(*a); took.append(time.time() - t0); took.append(r.returncode)
    y = play(tone(5), [(1.5, lambda: change("apply", "B")), (3, lambda: change("-y", "undo"))])
    s = int(np.argmax(abs(y[:, 0]) > 1e-3)); body = slice(s + FS // 2, s + int(4.5 * FS))
    check("change of profile while playing, without clicks", took[1] == took[3] == 0 and db(high(y)[body].max()) < -70, f"highest {db(high(y)[body].max()):.1f} dBFS, {took[0]:.2f} s")
    r = cli("apply", "B"); check("apply B", r.returncode == 0, r.stderr); d = null_db(play(pink), filtered(pink, .5)); check("the other profile is applied exactly", d < -120, f"{d} dB")
    r = call("undo"); check("louder profile asks first", "louder" in r.get("confirm", "") and r["status"]["name"] == "B", r.get("confirm", ""))
    r = cli("match", "off"); check("turning matching off asks first", r.returncode == 1 and "louder" in r.stdout and not status()["no_match"])

    # Filters that boost by 10 dB and delay by 50 ms. The export itself needs no headroom and no alignment.
    b_gain = status()["bypass_gain"]
    cli("import", variant("d", 4, delay=2400), "D"); cli("-y", "apply", "D"); t = status(); head = 10 ** ((-t["louder"] - t["bypass_gain"]) / 20)
    d = null_db(play(pink), filtered(np.r_[np.zeros((2400, 2)), pink][:n], 4 * head))
    check("boosting filters: lowered, and applied exactly", d < -120 and -11 < db(head) < -10, f"{d} dB, headroom {db(head):.2f} dB")
    x = np.zeros((2 * FS, 2)); x[FS // 2] = x[FS * 3 // 2] = .5
    y = abs(play(x, [(1, lambda: call("switch"))])[:, 0]); first = int(np.argmax(y > 1e-3)); a = first + int(y[first:first + FS // 2].argmax()); b = a + FS // 2 + int(y[a + FS // 2:].argmax())
    check("both paths arrive at the same time", abs(b - a - FS) <= 10, f"{b - a - FS} samples apart")
    cli("-y", "apply", "B"); call("switch", path="BYPASSED"); t = call("set", offset=-1.0)["status"]
    check("adjusting the bypass level keeps bypass on", t["path"] == "BYPASSED" and abs(t["bypass_gain"] - b_gain + 1) < .01)
    call("set", offset=0.0, confirmed={"bypass": 1.0}); call("switch", path="FILTERS ON")

    volume(OUT, 80, False); ok = wait(lambda: volume(VIRTUAL) == (80, False), 2); check("volume set on the device shows on the virtual output", ok, str(volume(VIRTUAL)))
    t0 = time.time(); volume(VIRTUAL, 50, False); ok = wait(lambda: volume(OUT) == (50, False), 2); check("volume keys act on the device", ok, f"{(time.time() - t0) * 1000:.0f} ms")
    volume(VIRTUAL, 50, True); ok = wait(lambda: volume(OUT) == (50, True), 2); volume(VIRTUAL, 50, False); check("so does mute", ok and wait(lambda: volume(OUT) == (50, False), 2))
    cli("import", variant("c", 1, 44100), "C"); r = cli("apply", "C"); check("44.1 kHz filters are refused", r.returncode == 1 and "44100" in r.stderr and status()["name"] == "B", r.stderr.strip())
    bad = glob.glob(TMP + "/data/easycamilla/profiles/a/v1/*FL.wav")[0]; b = bytearray(open(bad, "rb").read()); b[5000] ^= 1; open(bad, "wb").write(b)
    r = cli("apply", "A"); check("damaged library file is refused", r.returncode == 1 and "has changed" in r.stderr and status()["name"] == "B")
    r = cli("remove", "B"); check("the active profile cannot be removed", r.returncode == 1 and "active" in r.stderr)

    # OUT is at 50%, which is -18 dB. RAW, where players go back to, is at 100%.
    up = status()["louder"] + 18.06; r = cli("off"); asked = re.search(r"about (\d+) dB louder", r.stdout)
    check("off asks first, for the filters and the louder output together", r.returncode == 1 and asked and abs(int(asked[1]) - up) < 1 and running(), r.stdout.strip())
    r = cli("-y", "off"); check("confirmed: off restores the route, volumes stay", r.returncode == 0 and default() == RAW and volume(RAW) == (100, False) and volume(OUT) == (50, False) and VIRTUAL not in sh("pactl", "list", "short", "sinks"), str((volume(RAW), volume(OUT))))
    check("off stops the engine", not pids("camilladsp"))
    check("the original export is unchanged", digest() == original)

def output():
    two, mono = "cuitest_two" + RUN, "cuitest_mono" + RUN
    modules[two] = null_sink(two)
    modules[mono] = sh("pactl", "load-module", "module-null-sink", "sink_name=" + mono, "rate=48000", "channels=1", "channel_map=mono")
    cli("import", EXPORT, "A"); r = cli("apply", "A"); check("apply", r.returncode == 0, r.stderr)
    volume(OUT, 30, False); wait(lambda: volume(VIRTUAL)[0] == 30, 2); volume(two, 90, False)

    raw, old = Recorder(RAW), Recorder(OUT); p = player(np.tile(pink, (3, 1))); time.sleep(1.5); t0 = time.time()
    r = cli("output", two); took = time.time() - t0; ok = running() and status()["output"] == two; time.sleep(.3); cut = len(old.stop()); late = Recorder(OUT); time.sleep(1.2)
    check("change the output while playing", r.returncode == 0 and ok and default() == VIRTUAL, f"{took:.1f} s {r.stderr}")
    check("the old output is silent", abs(late.stop()).max() == 0); p.terminate(); p.wait(); check("nothing came out unfiltered", abs(raw.stop()).max() == 0)
    check("a louder device is turned down to the current volume", volume(two) == (30, False) and volume(VIRTUAL) == (30, False), str(volume(two)))
    volume(OUT, 10, False); cli("output", OUT); check("a softer device keeps its volume", volume(OUT) == (10, False) and volume(VIRTUAL) == (10, False) and volume(two) == (30, False), str(volume(OUT)))
    r = cli("output", mono); check("a mono device is refused, the old one stays", r.returncode == 1 and "left and right" in r.stderr and status()["output"] == OUT and running(), r.stderr.strip())
    r = cli("output", "nothing"); check("an unknown device is refused", r.returncode == 1 and running() and status()["output"] == OUT)
    cli("output", two); volume(two, 100, False); wait(lambda: volume(VIRTUAL)[0] == 100, 2)
    d = null_db(play(pink, sink=two), filtered(pink)); check("the filters are exact on the new output", d < -120, f"{d} dB")

    def beeps(side, sink):
        rec = Recorder(sink); time.sleep(1.4); skip = int(1.2 * FS); r = cli("test", side); time.sleep(.4); y = abs(rec.stop())[skip:]; on, off = (0, 1) if side == "left" else (1, 0)
        loud = np.convolve(y[:, on], np.ones(960) / 960, "same") > .002 * max(y[:, on].max() / .05, 1e-6); starts = int((np.diff(loud.astype(int)) == 1).sum())
        return r.returncode == 0 and y[:, off].max() < 1e-6 and .001 < y[:, on].max() < .06 and starts == (1 if side == "left" else 2), f"{db(y[:, on].max()):.0f} dBFS, {starts} beep(s), other side {db(y[:, off].max()):.0f}"
    for side in ("left", "right"): check(f"test tone {side}, through the filters", *beeps(side, two))

    sh("pactl", "unload-module", modules.pop(two)); wait(lambda: "waiting" in status()["state"]); volume(OUT, 100, False)
    r = cli("output", OUT); check("unplugged: choosing another output brings the sound back", r.returncode == 0 and running() and null_db(play(pink), filtered(pink)) < -120, r.stderr)
    cli("-y", "off"); check("off stays on the chosen output", default() == OUT, default()); check("test tone while the filters are off", *beeps("right", OUT))
    r = cli("outputs"); check("the list marks the chosen output", any(l.startswith("*") for l in r.stdout.splitlines()) and VIRTUAL not in r.stdout)

def window():
    sp.Popen([BIN, "daemon"], env=ENV, stdout=sp.DEVNULL, stderr=sp.DEVNULL); wait(lambda: status())
    env = dict(ENV, EXPORT=EXPORT, **{k: sh("go", "env", k) for k in ("GOCACHE", "GOMODCACHE", "GOPATH")})
    r = sp.run(["go", "test", "-tags", "live", "-count=1", "-run", "TestLive", "./internal/ui"], cwd=ROOT, env=env, capture_output=True, text=True)
    check("the window controls the real core", r.returncode == 0, (r.stdout + r.stderr)[-1500:] if r.returncode else "")
    check("filters play after the window is gone", running() and default() == VIRTUAL and null_db(play(pink), filtered(pink)) < -120)

def ws(*commands):
    import asyncio, websockets
    a = open(f"/proc/{pids('camilladsp')[0]}/cmdline").read().split("\0")
    async def talk():
        async with websockets.connect("ws://127.0.0.1:" + a[a.index("-p") + 1]) as w:
            for c in commands: await w.send(json.dumps(c)); await w.recv()
    asyncio.run(talk())

def refused():
    try: ws("GetVersion")
    except OSError: return True

def healed(name, action, restarts):
    """action disturbs the sound; it must come back by itself, never through RAW."""
    raw = Recorder(RAW); p = player(np.tile(pink, (4, 1))); time.sleep(.7); action()
    ok = wait(lambda: running() and status()["restarts"] == restarts and status()["path"] == "FILTERS ON", 12); time.sleep(.5)
    p.terminate(); p.wait(); leak = abs(raw.stop()).max()
    d = null_db(play(pink[:2 * FS]), filtered(pink[:2 * FS])) if ok else 0
    check(name, ok and d < -120 and leak == 0, f"{d} dB, leak {leak}, problem: {status().get('problem', '')[:90]!r}")

def recovery():
    cli("import", EXPORT, "A"); r = cli("apply", "A"); check("apply", r.returncode == 0, r.stderr)
    kill = lambda: os.kill(pids("camilladsp")[0], signal.SIGKILL)
    healed("engine crash: the filters come back", kill, 1)
    restarts = 1
    if status().get("open"):  # CamillaDSP could not be closed to other programs on this computer
        healed("both paths opened by another program: repaired", lambda: ws({"SetFaderMute": [2, False]}), 1)
        healed("configuration changed by another program: repaired", lambda: ws({"SetConfigValue": ["/filters/app_trim/parameters/gain", -3.0]}), 2); restarts = 2
    else: check("another program cannot connect to CamillaDSP", refused())
    def unplug():
        sh("pactl", "unload-module", modules[OUT]); unplug.waiting = wait(lambda: "waiting" in status()["state"]); time.sleep(.5)
        modules[OUT] = null_sink(OUT)
    healed("output unplugged and back: the filters come back", unplug, restarts); check("status shows that it waits for the output", unplug.waiting)

    volume(RAW, 100, False); raw = Recorder(RAW); p = player(np.tile(pink, (4, 1))); time.sleep(.5)
    for _ in range(4):
        wait(lambda: pids("camilladsp") and status()["state"] != "stopped" and status()["path"] == "FILTERS ON", 4)
        if pids("camilladsp"): kill()
        time.sleep(.3)
    ok = wait(lambda: status()["state"] == "stopped"); time.sleep(.5); p.terminate(); p.wait()
    check("crash loop: stops, normal output muted, reported", ok and default() == RAW and volume(RAW)[1] and abs(raw.stop()).max() == 0 and "muted for safety" in cli("status").stdout)

    cli("start"); ok = running(); check("start: filters on again, normal output released", ok and volume(RAW) == (100, False), str(volume(RAW)))

    # As after a restart of PipeWire. RAW stands for the output that takes over.
    volume(VIRTUAL, 70, False); wait(lambda: volume(OUT)[0] == 70, 2); raw = Recorder(RAW); p = player(np.tile(pink, (4, 1))); time.sleep(.7)
    module = [l.split()[0] for l in sh("pactl", "list", "short", "modules").splitlines() if "sink_name=" + VIRTUAL in l][0]
    sh("pactl", "unload-module", module); sh("pactl", "set-default-sink", RAW)
    ok = wait(lambda: running() and status()["path"] == "FILTERS ON" and default() == VIRTUAL, 15); time.sleep(.5); p.terminate(); p.wait()
    leak = (abs(raw.stop()).max(axis=1) > 0).sum() / FS * 1000; after = volume(OUT); volume(OUT, 100, False); wait(lambda: volume(VIRTUAL)[0] == 100, 2)
    d = null_db(play(pink[:2 * FS]), filtered(pink[:2 * FS])) if ok else 0
    check("virtual output lost: the filters come back, at the same volume", ok and after == (70, False) and d < -120, f"{d} dB, {after}")
    check("the output that took over was muted at once, and released later", leak < 600 and volume(RAW) == (100, False), f"{leak:.0f} ms unfiltered, {volume(RAW)}")

    stop = lambda: ([os.kill(d, signal.SIGTERM) for d in pids("easycamilla")], wait(lambda: not pids("easycamilla")))
    def login():
        log = open(TMP + "/daemon.txt", "w"); sp.Popen([BIN, "daemon"], env=ENV, stdout=log, stderr=log); return wait(running)
    stop(); check("logout: route restored, muted", default() == RAW and volume(RAW)[1])
    ok = login(); check("login: filters on, other output released", ok and default() == VIRTUAL and volume(RAW) == (100, False), str(volume(RAW)))

    stop(); settings(RAW); volume(RAW, 80, False); login()  # from here on, the filters play on the normal output itself
    volume(VIRTUAL, 40, False); wait(lambda: volume(RAW)[0] == 40, 2); stop(); v = volume(RAW); check("logout: muted, at the volume of the user", v == (40, True), str(v))
    ok = login(); v = volume(RAW); check("login: last profile, filters on, unmuted, same volume", ok and status()["name"] == "A" and v == (40, False) and volume(VIRTUAL) == v, str(v))
    volume(VIRTUAL, 40, True); wait(lambda: volume(RAW)[1], 2); stop(); login(); v = volume(RAW); check("a mute of the user survives logout and login", v == (40, True), str(v))
    volume(VIRTUAL, 40, False); wait(lambda: not volume(RAW)[1], 2); stop(); volume(RAW, 40, False); cli("status"); cli("-y", "off"); time.sleep(1.2); volume(RAW, 40, True); cli("start"); v = volume(RAW)
    check("a mute set while the filters are off stays too", v == (40, True), str(v)); volume(VIRTUAL, 40, False); wait(lambda: not volume(RAW)[1], 2)

    os.kill(pids("easycamilla")[0], signal.SIGKILL); ok = wait(lambda: not pids("camilladsp"), 4); check("killed: the engine stops too", ok and default() == VIRTUAL)
    r = cli("restore"); check("restore: normal output is back, muted", r.returncode == 0 and default() == RAW and volume(RAW) == (40, True), r.stderr)
    cli("start"); os.kill(pids("easycamilla")[0], signal.SIGKILL); wait(lambda: not pids("camilladsp"), 4); time.sleep(6)
    asleep = "SUSPENDED" in [l for l in sh("pactl", "list", "short", "sinks").splitlines() if RAW in l][0]; r = cli("start")
    check("killed, output asleep: the next start repairs by itself", asleep and r.returncode == 0 and running() and volume(RAW) == (40, False), r.stderr + str(volume(RAW)))

try:
    {"sound": sound, "recovery": recovery, "window": window, "output": output}[PART]()
finally:
    for p in pids("easycamilla"): os.kill(p, signal.SIGTERM)
    ended = wait(lambda: not pids("easycamilla"), 12)
    r = cli("restore"); left = VIRTUAL in sh("pactl", "list", "short", "sinks")
    check("everything is cleaned up", ended and r.returncode == 0 and not left, r.stdout + r.stderr)
    sh("pactl", "set-default-sink", before)
    for m in modules.values(): sh("pactl", "unload-module", m)
    shutil.rmtree(TMP)
    changed = [name for name, was in real.items() if volume(name) != was]
    for name in changed: volume(name, *real[name])
    check("real outputs are as before", not changed and default() == before, str(changed or ""))
print("FAILED: " + ", ".join(failed) if failed else "all passed"); sys.exit(bool(failed))
