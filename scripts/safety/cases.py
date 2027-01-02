"""The cases of scripts/safety_test.sh. Runs inside the container.

Usage: cases.py <case>, or without a case: list them.
"""
import glob, json, math, os, re, signal, socket, struct, subprocess as sp, sys, time

VIRTUAL = "easycamilla_input"
HOME = "/home/tester"
STATE, CONFIG = HOME + "/.local/state/easycamilla", HOME + "/.config/easycamilla"
ENV = dict(os.environ, LC_ALL="C")
failed = []


def check(name, ok, detail=""):
    print("ok    " if ok else "WRONG ", name, "" if ok and not detail else f"[{detail}]")
    if not ok:
        failed.append(name)


def sh(*a):
    return sp.run(a, capture_output=True, text=True, env=ENV).stdout.strip()


def app(*a, answer=None):
    """Runs easycamilla. Without an answer, a question is not confirmed."""
    r = sp.run(["easycamilla", *a], capture_output=True, text=True, env=ENV, input=answer or "")
    return r.returncode, r.stdout + r.stderr


def wait(what, seconds=8):
    end = time.time() + seconds
    while time.time() < end:
        if what():
            return True
        time.sleep(0.05)
    return False


def pids(name):
    return [int(p) for p in sh("pgrep", "-x", name).split()]


def stop(name, sig):
    for p in pids(name):
        os.kill(p, sig)
    wait(lambda: not pids(name))


# ---- the sound system


class Audio:
    procs = []

    def stop(self):
        for p in reversed(self.procs):
            p.terminate()
            p.wait()
        self.procs = []

    def start(self):
        if "DBUS_SESSION_BUS_ADDRESS" not in ENV:  # WirePlumber needs it
            ENV["DBUS_SESSION_BUS_ADDRESS"] = sh("dbus-daemon", "--session", "--fork", "--print-address=1")
        quiet = dict(stdout=sp.DEVNULL, stderr=sp.DEVNULL, env=ENV)
        self.procs = [sp.Popen(["pipewire"], **quiet)]
        wait(lambda: os.path.exists(os.environ["XDG_RUNTIME_DIR"] + "/pipewire-0"))
        time.sleep(0.3)
        self.procs += [sp.Popen(["wireplumber"], **quiet), sp.Popen(["pipewire-pulse"], **quiet)]
        if not wait(lambda: "PipeWire" in sh("pactl", "info")):
            sys.exit("PipeWire does not start")
        time.sleep(0.7)

    def restart(self):
        self.stop()
        time.sleep(0.3)
        self.start()


audio = Audio()


def sink(name, percent=None, mute=False, channels="front-left,front-right", description=None, audible=False):
    """audible: a recording of it follows the volume and the mute, so it is what you hear."""
    args = ["sink_name=" + name, "rate=48000", f"channels={channels.count(',') + 1}", "channel_map=" + channels]
    if description:
        args.append("sink_properties=node.description=\"" + description.replace(" ", "\\ ") + "\"")
    if audible:
        args.append("sink_properties=monitor.channel-volumes=true")
    module = sh("pactl", "load-module", "module-null-sink", *args)
    wait(lambda: name in sinks())
    if percent is not None:
        time.sleep(0.3)  # WirePlumber first restores what it remembers
        put(name, percent, mute)
    return module


def unplug(name):
    for l in sh("pactl", "list", "short", "modules").splitlines():
        if f"sink_name={name} " in l:
            sh("pactl", "unload-module", l.split()[0])


def sinks():
    return [l.split("\t")[1] for l in sh("pactl", "list", "short", "sinks").splitlines()]


def put(name, percent, mute=False):
    sh("pactl", "set-sink-volume", name, f"{percent}%")
    sh("pactl", "set-sink-mute", name, str(int(mute)))


def level(name):
    v = re.search(r"(\d+)%", sh("pactl", "get-sink-volume", name))
    return (int(v[1]) if v else None, sh("pactl", "get-sink-mute", name).endswith("yes"))


def default():
    return sh("pactl", "get-default-sink")


def is_level(name, sink, percent, mute=False):
    """Waits for a level, and checks that it stays."""
    wait(lambda: level(sink) == (percent, mute), 4)
    time.sleep(0.3)
    now = level(sink)
    check(name, now == (percent, mute), f"{sink} is at {now[0]}%{' muted' if now[1] else ''}")


def music():
    """A player, which also keeps the outputs awake."""
    return sp.Popen(["pacat", "--playback", "--raw", "--format=float32le", "--rate=48000", "--channels=2", "/dev/zero"], stderr=sp.DEVNULL, env=ENV)


# ---- the program


def export(folder, gain):
    """A Cavern export of one tap per channel: it only changes the volume."""
    os.makedirs(folder)
    yml = "filters:\n"
    for side in ("FL", "FR"):
        wav = b"RIFF" + struct.pack("<I", 40) + b"WAVEfmt " + struct.pack("<IHHIIHH", 16, 3, 1, 48000, 192000, 4, 32) + b"data" + struct.pack("<If", 4, gain)
        open(f"{folder}/x {side}.wav", "wb").write(wav)
        yml += f"  {side}:\n    type: Conv\n    parameters: {{type: Wav, filename: x {side}.wav}}\n"
    yml += "pipeline:\n" + "".join(f"  - {{type: Filter, channel: {i}, names: [{s}]}}\n" for i, s in enumerate(("FL", "FR")))
    open(folder + "/x.yml", "w").write(yml)


def prepare(output="", **outputs):
    """Starts the sound system with these outputs. Room lowers the sound by 10 dB, Soft by 40 dB."""
    if not audio.procs:
        audio.start()
    for name, v in outputs.items():
        sink(name, *(v if isinstance(v, tuple) else (v,)))
    first = next(iter(outputs), None) or default()
    sh("pactl", "set-default-sink", first)
    if not wait(lambda: default() == first and first + ":playback_FL" in sh("pw-link", "-i")):
        sys.exit("the sound system of the test does not work")
    engine = glob.glob(HOME + "/.local/share/easycamilla/engine/*/camilladsp")[0]
    os.makedirs(CONFIG)
    json.dump({"output": output, "allow_virtual": True, "engine": engine}, open(CONFIG + "/settings.json", "w"))
    for name, gain in (("Room", 10 ** -0.5), ("Soft", 0.01)):
        export("/tmp/" + name, gain)
        app("import", "/tmp/" + name, name)
    time.sleep(0.3)


def on(*a):
    code, out = app(*(a or ("apply", "room")))
    check("the filters are on", code == 0 and default() == VIRTUAL and "FILTERS ON" in out, out if code else "")
    time.sleep(0.5)


def call(**q):
    s = socket.socket(socket.AF_UNIX)
    s.connect(STATE + "/control.sock")
    s.sendall(json.dumps({"version": 2, **q}).encode())
    r = b""
    while b := s.recv(65536):
        r += b
    return json.loads(r)


def says(name, out, *texts):
    check(name, all(t in out for t in texts), " ".join(out.split()))


# ---- the cases


def off_returns_to_the_chosen_output():
    prepare(speaker=100, dac=30)
    music()
    on()
    app("output", "dac")
    is_level("on dac", "dac", 30)
    code, out = app("off")
    says("off asks, for the filters only", out, "about 10 dB louder", "cancelled")
    app("-y", "off")
    check("players are on dac, not on the louder speaker", default() == "dac", default())
    is_level("dac keeps its volume", "dac", 30)


def off_to_a_louder_device():
    prepare("dac", speaker=100, dac=50)
    # At the first start, the volume is that of the softest: dac.
    on()
    code, out = app("off")
    says("the question counts the device too: 10 + 18 dB", out, "about 28 dB louder", "another output")
    put(VIRTUAL, 50, True)
    is_level("the user mutes", "dac", 50, True)
    app("-y", "off")
    check("players are on speaker", default() == "speaker", default())
    is_level("the mute goes along", "speaker", 100, True)


def crash_after_a_change_of_output():
    prepare(speaker=100, dac=30)
    on()
    app("output", "dac")
    stop("easycamilla", signal.SIGKILL)
    app("restore")
    check("restore returns to dac", default() == "dac", default())
    is_level("and mutes it", "dac", 30, True)
    is_level("speaker is as it was", "speaker", 100)


def mute_survives_a_change_of_output():
    prepare(speaker=50, dac=50)
    music()
    on()
    put(VIRTUAL, 50, True)
    is_level("the mute key", "speaker", 50, True)
    code, out = app("output", "dac")
    check("the output changes", code == 0, out)
    is_level("dac is muted", "dac", 50, True)
    is_level("the virtual output too", VIRTUAL, 50, True)
    says("status says so", app("status")[1], "The output is muted")
    put(VIRTUAL, 50, False)
    is_level("unmuted by the user", "dac", 50)


def start_on_a_louder_output():
    prepare(speaker=20, dac=100)
    music()
    on()
    app("-y", "off")
    time.sleep(0.5)
    app("output", "dac")
    on("start")
    is_level("dac is as loud as the speaker was", "dac", 20)
    is_level("the virtual output too", VIRTUAL, 20)


def login():
    sp.Popen(["easycamilla", "daemon"], env=ENV, stdout=sp.DEVNULL, stderr=sp.DEVNULL)


def login_on_dac(name, percent, mute=False, before=lambda: None):
    """Logout and login, with the speaker as the default output. dac is the chosen one."""
    stop("easycamilla", signal.SIGTERM)
    sh("pactl", "set-default-sink", "speaker")
    before()
    login()
    check(name + ": the filters are on", wait(lambda: default() == VIRTUAL))
    is_level(name, "dac", percent, mute)


def paused_player():
    """A player that is paused, as the browser with a video that waits."""
    code = """
import ctypes as c
pa = c.CDLL("libpulse.so.0")
for f in ("pa_mainloop_new", "pa_mainloop_get_api", "pa_context_new", "pa_stream_new"): getattr(pa, f).restype = c.c_void_p
class Spec(c.Structure): _fields_ = [("format", c.c_int), ("rate", c.c_uint32), ("channels", c.c_uint8)]
loop = c.c_void_p(pa.pa_mainloop_new()); x = c.c_void_p(pa.pa_context_new(c.c_void_p(pa.pa_mainloop_get_api(loop)), b"player"))
pa.pa_context_connect(x, None, 0, None)
while pa.pa_context_get_state(x) != 4: pa.pa_mainloop_iterate(loop, 1, None)
s = c.c_void_p(pa.pa_stream_new(x, b"music", c.byref(Spec(5, 48000, 2)), None))
pa.pa_stream_connect_playback(s, None, None, 1, None, None)
while True: pa.pa_mainloop_iterate(loop, 1, None)
"""
    return sp.Popen([sys.executable, "-c", code], env=ENV)


def players():
    return [(p["corked"], p["properties"].get("application.name")) for p in json.loads(sh("pactl", "--format=json", "list", "sink-inputs") or "[]")]


def login_keeps_the_volume():
    prepare("dac", speaker=10, dac=50)
    sh("pactl", "set-default-sink", "dac")
    on()
    login_on_dac("login, a softer output is the default", 50)
    login_on_dac("once more", 50)
    quiet = lambda: put("speaker", 10, False) or app("status") and put("speaker", 10, True)
    login_on_dac("the default output is muted by the user, and nothing plays", 50, before=quiet)
    p = paused_player()
    login_on_dac("a paused player on it", 50, before=quiet)
    check("control: pactl lists a paused player", any(corked for corked, _ in players()), players())
    p.kill()
    login_on_dac("dac was reset to 90%", 50, before=lambda: put("dac", 90))


def login_while_music_plays():
    prepare("dac", speaker=40, dac=50)
    sh("pactl", "set-default-sink", "dac")
    on()
    stop("easycamilla", signal.SIGTERM)
    unplug("dac")
    sh("pactl", "set-default-sink", "speaker")
    login()
    m = music()
    wait(lambda: level("speaker")[1])
    put("speaker", 40, False)  # the user listens without the filters
    time.sleep(1)
    out = app("status")[1]
    says("status says where the sound is", out, "Without filters", "sound plays on speaker", "without the filters")
    check("and not that it is silent", "Silent" not in out, out)
    put("speaker", 10, True)
    sink("dac")
    check("dac is connected: the filters are on", wait(lambda: default() == VIRTUAL))
    is_level("as soft as the sound was, and muted", "dac", 10, True)
    m.kill()


def login_on_a_new_output():
    """Chosen while the filters were off. The dialog promised that it does not get louder."""
    prepare(speaker=20, dac=100)
    on()
    stop("easycamilla", signal.SIGTERM)
    s = json.load(open(CONFIG + "/settings.json"))
    json.dump(dict(s, output="dac"), open(CONFIG + "/settings.json", "w"))
    login()
    check("the filters are on", wait(lambda: default() == VIRTUAL))
    is_level("nothing plays, and no last volume is known: the lowest of both", "dac", 20)
    put(VIRTUAL, 35)
    is_level("the volume keys", "dac", 35)
    login_on_dac("the next login keeps it", 35)


def mute_survives_a_restart_of_pipewire():
    prepare("speaker", speaker=50)
    on()
    put(VIRTUAL, 50, True)
    is_level("the user mutes", "speaker", 50, True)
    time.sleep(1.2)
    audio.stop()
    sh("rm", "-rf", HOME + "/.local/state/wireplumber")  # the device comes back as its hardware says
    audio.start()
    sink("speaker")
    check("the filters are back", wait(lambda: default() == VIRTUAL))
    is_level("still muted, at the same volume", "speaker", 50, True)
    put(VIRTUAL, 50, False)
    is_level("unmuted by the user", "speaker", 50)


def pipewire_away_for_long():
    prepare("speaker", speaker=50)
    on()
    audio.stop()
    daemon = pids("easycamilla")[0]
    time.sleep(36)
    used = lambda: sum(int(x) for x in open(f"/proc/{daemon}/stat").read().rsplit(")", 1)[1].split()[11:15])
    a = used()
    time.sleep(7)  # longer than the 10 + 30 s after which it gave up before
    percent = (used() - a) * 100 / os.sysconf("SC_CLK_TCK") / 7
    check("waiting costs less than 5% of a core", percent < 5, f"{percent:.1f}%")
    audio.start()
    sh("pactl", "load-module", "module-null-sink", "sink_name=hdmi", "rate=48000", "channels=2")
    check("another output appears first: muted", wait(lambda: level("hdmi")[1], 2), level("hdmi"))
    sink("speaker")
    check("the filters are back", wait(lambda: default() == VIRTUAL))
    is_level("at the same volume", "speaker", 50)


def old_background_process():
    """0.1.0 turned the filters on, then the package was upgraded. That process knows other requests,
    and it applied the volume twice: 50% sounded like 25%."""
    old = "/app/old/easycamilla"
    if not os.path.exists(old):
        print("the build of 0.1.0 is missing")
        sys.exit(77)
    audio.start()
    sink("speaker", 50, audible=True)
    prepare("speaker")
    tone()

    def started():
        stop("easycamilla", signal.SIGTERM)
        for f in glob.glob(STATE + "/last-volume.json"):  # 0.1.0 has no such file
            os.remove(f)
        put("speaker", 50)
        sp.run([old, "-y", "apply", "room"], env=ENV, capture_output=True)
        check("0.1.0 has the filters on", default() == VIRTUAL and os.readlink(f"/proc/{pids('easycamilla')[0]}/exe") == old)
        return pids("easycamilla")[0]

    def as_loud(name):
        now = loudness("speaker")
        check(name, abs(now - before) < 1, f"{before:.1f} dBFS, now {now:.1f}")

    first = started()
    before = loudness("speaker")
    code, out = app("status")
    says("looking: status", out, "FILTERS ON", "Room")
    app("list")
    app("doctor")
    check("changes nothing", pids("easycamilla") == [first] and default() == VIRTUAL)
    code, out = app("off")
    says("off asks", out, "10 dB louder", "cancelled")
    check("another process has the filters on now", first not in pids("easycamilla") and default() == VIRTUAL, default())
    as_loud("as loud as before")
    is_level("because the speaker has the volume that was heard", "speaker", 25)
    app("-y", "off")
    check("off works", default() == "speaker", default())
    is_level("the volume stays", "speaker", 25)
    started()
    for name in ("after an upgrade and a login, as loud as before", "and after the next login"):
        stop("easycamilla", signal.SIGTERM)
        login()
        check("login: the filters of the new version are on", wait(lambda: default() == VIRTUAL) and os.readlink(f"/proc/{pids('easycamilla')[0]}/exe") != old)
        as_loud(name)
    started()
    code, out = app("-y", "apply", "soft")
    says("apply works", out, "FILTERS ON", "Soft")
    started()
    code, out = app("leave")
    says("removal works", out, "MUTED")
    check("nothing runs", code == 0 and not pids("easycamilla") and not pids("camilladsp") and default() == "speaker")


# ---- what you hear


def tone():
    """-6 dBFS. Through Soft it is -46 dBFS, so a moment without the filters is clear."""
    block = b"".join(struct.pack("<ff", *(2 * (0.5 * math.sin(2 * math.pi * 1000 * i / 48000),))) for i in range(48000))
    open("/tmp/tone", "wb").write(block * 90)
    return sp.Popen(["pacat", "--playback", "--raw", "--format=float32le", "--rate=48000", "--channels=2", "--latency-msec=50", "/tmp/tone"], stderr=sp.DEVNULL, env=ENV)


class Recording:
    """What comes out of a device. Linked by hand: a recorder with a target moves along with the default output."""

    count = 0

    def __init__(self, name):
        Recording.count += 1
        node, self.file = f"rec{Recording.count}", f"/tmp/rec{Recording.count}.wav"
        self.p = sp.Popen(["pw-record", "--target", "0", "--rate", "48000", "--channels", "2", "--format", "f32", "--latency", "20ms", "-P", "{node.name=" + node + "}", self.file],
                          stdout=sp.DEVNULL, stderr=sp.DEVNULL, env=ENV)
        linked = lambda: all(f"{node}:input_{c}" in sh("pw-link", "-i") for c in ("FL", "FR"))
        if not wait(linked):
            sys.exit("the recorder of the test does not work")
        for c in ("FL", "FR"):
            sh("pw-link", f"{name}:monitor_{c}", f"{node}:input_{c}")
        time.sleep(0.4)

    def peaks(self):
        """The level of each 10 ms, in dBFS."""
        self.p.terminate()
        self.p.wait()
        b = open(self.file, "rb").read()
        b = b[b.index(b"data") + 8 :]
        x = struct.unpack(f"<{len(b) // 4}f", b[: len(b) // 4 * 4])[::2]
        return [20 * math.log10(max(max(map(abs, x[i : i + 480])), 1e-6)) for i in range(0, len(x) - 480, 480)]


def loudness(name):
    time.sleep(0.6)
    r = Recording(name)
    time.sleep(0.3)
    return max(r.peaks()[-20:])


def heard(name, rec, limit, silent_after=False, sound=True):
    """Nothing above the limit, and at the end either the sound or silence."""
    p = rec.peaks()
    loud = sum(v > limit for v in p) * 10
    end = max(p[-20:])
    fine = (end < -100) if silent_after else (end > limit - 6 if sound else True)
    check(name, loud == 0 and fine, f"loudest {max(p):.0f} dBFS, {loud} ms above {limit}, at the end {end:.0f}, {len(p) / 100:.1f} s")


def nothing_loud_is_heard():
    audio.start()
    for name in ("speaker", "dac"):
        sink(name, 100, audible=True)
    prepare("speaker")
    sh("pactl", "set-default-sink", "speaker")
    tone()
    r = Recording("speaker")
    time.sleep(0.5)
    p = r.peaks()
    check("control: the recording hears the tone without the filters", -7 < max(p) < -5, f"{max(p):.0f} dBFS")
    app("-y", "apply", "soft")
    time.sleep(0.5)
    for i in (1, 2):
        r = Recording("speaker")
        stop("easycamilla", signal.SIGTERM)
        time.sleep(0.5)
        heard(f"{i}: logout", r, -43, silent_after=True)
        r = Recording("speaker")
        app("start")
        time.sleep(0.7)
        heard(f"{i}: turned on", r, -43)
    a, b = Recording("speaker"), Recording("dac")
    app("output", "dac")
    time.sleep(0.7)
    heard("change of output: the old one", a, -43, silent_after=True)
    heard("change of output: the new one", b, -43)
    r = Recording("dac")
    stop("easycamilla", signal.SIGKILL)
    app("restore")
    time.sleep(0.5)
    heard("crash, then restore", r, -43, silent_after=True)
    r = Recording("dac")
    app("start")
    time.sleep(0.7)
    heard("turned on again", r, -43)
    r = Recording("dac")
    code, out = app("leave")
    time.sleep(0.5)
    heard("removal", r, -43, silent_after=True)
    says("it says so", out, "MUTED")


def the_figure_is_what_you_hear():
    """Room lowers the sound by 10 dB. The volume lowers it too, and only once."""
    audio.start()
    for name in ("speaker", "dac"):
        sink(name, 50, audible=True)
    prepare("speaker")
    sh("pactl", "set-default-sink", "speaker")
    put("dac", 100)
    tone()

    def measure(what, name, percent):
        is_level(what, name, percent)
        plain = -6 + 60 * math.log10(percent / 100)
        filtered = loudness(name)
        check(f"{what}: with the filters, 10 dB softer", abs(plain - filtered - 10) < 0.5, f"{plain - filtered:.1f} dB")
        app("toggle")
        bypassed = loudness(name)
        check(f"{what}: bypassed, as loud as with the filters", abs(bypassed - filtered) < 0.5, f"{bypassed - filtered:+.1f} dB")
        asked = re.search(r"about (\d+) dB louder", app("off")[1])
        app("-y", "off")
        after = loudness(name)
        check(f"{what}: off is as much louder as the question said", bool(asked) and abs(after - filtered - int(asked[1])) < 1, f"{after - filtered:.1f} dB, asked: {asked and asked[1]}")

    plain = loudness("speaker")
    check("control: a tone of -6 dBFS at 50%", abs(plain + 24.1) < 0.5, f"{plain:.1f} dBFS")
    on()
    measure("50%", "speaker", 50)
    on("start")
    put(VIRTUAL, 30)
    measure("30%, set with the volume keys", "speaker", 30)
    on("start")
    app("output", "dac")
    measure("on another output", "dac", 30)


def returning_device_is_not_loud():
    audio.start()
    sink("speaker", 30, audible=True)
    prepare("speaker")
    sh("pactl", "set-default-sink", "speaker")
    tone()
    app("-y", "apply", "soft")
    time.sleep(1)
    r = Recording("speaker")
    time.sleep(0.3)
    before = max(r.peaks())
    for name, away in (("unplugged", 2.5), ("a quick replug", 0)):
        unplug("speaker")
        time.sleep(away)
        sh("pactl", "load-module", "module-null-sink", "sink_name=speaker", "rate=48000", "channels=2", "sink_properties=monitor.channel-volumes=true")
        sh("pactl", "set-sink-volume", "speaker", "100%")
        r = Recording("speaker")
        check(name + ": the filters are back", wait(lambda: "FILTERS ON" in app("status")[1]))
        time.sleep(3)
        heard(f"{name}: never louder than the {before:.0f} dBFS of before", r, before + 1)


def crash_loop():
    prepare(speaker=50)
    on()
    for _ in range(4):
        if wait(lambda: pids("camilladsp"), 4):
            time.sleep(0.4)
            for p in pids("camilladsp"):
                os.kill(p, signal.SIGKILL)
    check("it stops, and the output is muted", wait(lambda: default() == "speaker" and level("speaker")[1]), default())
    check("the background process still runs", bool(pids("easycamilla")))
    # No command and no window looks. The background process does, each second.
    put("speaker", 50, False)
    time.sleep(1.6)
    put("speaker", 50, True)
    on("start")
    is_level("a later mute of the user stays", "speaker", 50, True)


def silence_is_explained():
    prepare(speaker=50)
    on()
    stop("easycamilla", signal.SIGTERM)
    is_level("logout mutes the output", "speaker", 50, True)
    out = app("status")[1]
    says("status says why, and what to do", out, "is muted for safety", "easycamilla start")
    on("start")
    is_level("turned on again", "speaker", 50)
    stop("easycamilla", signal.SIGKILL)
    wait(lambda: not pids("camilladsp"))
    out = app("status")[1]
    says("killed: status says why, and what to do", out, "background process was stopped", "easycamilla restore")
    app("restore")
    check("restore works", default() == "speaker", default())
    is_level("and mutes", "speaker", 50, True)
    put("speaker", 50, False)
    out = app("status")[1]
    check("nothing to explain after an unmute", "NOTE" not in out, out)


def name_with_an_accent():
    prepare(speaker=50)
    on()
    sink("airpods", description="Anna’s AirPods")
    noise = sp.run(["pactl", "--format=json", "list", "sinks"], capture_output=True, text=True, env=ENV).stderr
    check("control: pactl complains", "non-ASCII" in noise, noise[:80])
    code, out = app("outputs")
    check("the device is in the list, with a name", "airpods" in out and "(null)" not in out, out)
    code, out = app("-y", "off")
    check("off works", code == 0 and default() == "speaker", out)
    on("start")
    stop("easycamilla", signal.SIGKILL)
    code, out = app("restore")
    check("restore works", code == 0 and default() == "speaker", out)


def device_returns_louder():
    prepare("speaker", speaker=30, other=30)
    unplug("speaker")
    module = sink("speaker", 30)
    sh("pactl", "set-default-sink", "speaker")
    music()
    on()
    sh("pactl", "unload-module", module)
    says("unplugged", "waiting" if wait(lambda: "waiting" in app("status")[1]) else "", "waiting")
    module = sink("speaker")
    sh("pactl", "set-sink-volume", "speaker", "100%")
    check("the filters are back", wait(lambda: "FILTERS ON" in app("status")[1]))
    is_level("it returned at 100%", "speaker", 30)
    # Within a second: the program never sees that it was away.
    sh("pactl", "unload-module", module)
    sink("speaker")
    sh("pactl", "set-sink-volume", "speaker", "100%")
    time.sleep(3)
    is_level("a quick replug", "speaker", 30)
    is_level("and the virtual output", VIRTUAL, 30)
    put("speaker", 45)
    is_level("a change in the sound settings still works", VIRTUAL, 45)


def matching_off_asks():
    prepare(speaker=50)
    on()
    says("on: it asks", app("match", "off")[1], "10.0 dB louder", "cancelled")
    app("-y", "off")
    says("off: it asks too", app("match", "off")[1], "10.0 dB louder", "cancelled")
    app("match", "off", answer="y\n")
    on("start")
    out = app("apply", "soft")[1]
    says("a larger jump asks again", out, "40.0 dB louder", "cancelled")
    says("the first profile is still on", app("status")[1], "Profile: Room", "NOT matched")


def waiting_for_the_output():
    prepare("speaker", other=50, speaker=50)
    sh("pactl", "set-default-sink", "speaker")
    on()
    stop("easycamilla", signal.SIGTERM)
    unplug("speaker")
    p = sp.Popen(["easycamilla", "daemon"], env=ENV, stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    time.sleep(1.5)
    code, out = app("status")
    check("status works", code == 0, out[:200])
    says("and names the profile", out, "waiting for the output", "Profile: Room", "speaker")
    check("the waiting profile cannot be removed", "active" in app("-y", "remove", "room")[1])
    used = lambda: sum(int(x) for x in open(f"/proc/{p.pid}/stat").read().rsplit(")", 1)[1].split()[11:13])
    a = used()
    time.sleep(6)
    percent = (used() - a) * 100 / os.sysconf("SC_CLK_TCK") / 6
    check("waiting costs less than 2% of a core", percent < 2, f"{percent:.1f}%")
    sink("speaker")
    check("the filters come with the output", wait(lambda: default() == VIRTUAL))


def later_mute_of_the_user():
    prepare(speaker=50)
    on()
    stop("easycamilla", signal.SIGTERM)
    is_level("logout mutes the output", "speaker", 50, True)
    put("speaker", 50, False)
    app("status")  # as the open window does twice a second
    put("speaker", 50, True)
    on("start")
    is_level("a later mute of the user stays", "speaker", 50, True)
    put(VIRTUAL, 50, False)
    is_level("unmuted", "speaker", 50)
    stop("easycamilla", signal.SIGTERM)
    put("speaker", 50, False)
    app("list")  # any other command sees it too
    put("speaker", 50, True)
    on("start")
    is_level("a later mute stays again", "speaker", 50, True)


def surround_is_refused():
    prepare(surround=(50, False, "front-left,front-right,rear-left,rear-right,front-center,lfe"), speaker=50)
    out = app("doctor")[1]
    says("doctor", out, "MISSING  Output has two channels", "stereo profile")
    code, out = app("apply", "room")
    says("apply", out, "has 6 channels", "stereo profile")
    check("nothing has changed", code == 1 and default() == "surround" and level("surround")[1] is False)
    says("the list", app("outputs")[1], "6 channels, needs a stereo profile")
    says("output", app("output", "surround")[1], "has 6 channels")
    app("output", "speaker")
    on()


LIMIT = 0.15


def restart(late):
    prepare("speaker", speaker=50)
    on()
    time.sleep(1)
    for i in (1, 2, 3):
        audio.restart()
        time.sleep(late)
        sh("pactl", "load-module", "module-null-sink", "sink_name=speaker", "rate=48000", "channels=2")
        start, seen, loud = time.time(), None, 0.0
        before = start
        while time.time() < start + 2:
            bad = default() == "speaker" and sh("pactl", "get-sink-mute", "speaker").endswith("no")
            now = time.time()
            loud += (now - before) * bad
            before = now
        # Spec 7 names this limit. It includes one round of this loop.
        check(f"round {i}: muted as soon as it appears", loud < LIMIT, f"{loud * 1000:.0f} ms audible")
        check(f"round {i}: the filters are back", wait(lambda: default() == VIRTUAL and "FILTERS ON" in app("status")[1]))
        is_level(f"round {i}: at the same volume", "speaker", 50)
        time.sleep(1)


def pipewire_restart():
    restart(0)


def pipewire_restart_late_device():
    restart(0.6)


def unmute_while_waiting_holds():
    prepare("speaker", speaker=50)
    on()
    audio.restart()
    sink("hdmi")
    check("the output that appears is muted", wait(lambda: level("hdmi")[1]))
    put("hdmi", 40, False)
    time.sleep(2.5)
    is_level("an unmute by the user holds", "hdmi", 40)


def confirmation_is_for_one_figure():
    prepare(speaker=50)
    on()
    r = call(op="off")
    says("the question", r["confirm"], "10 dB")
    app("apply", "soft")
    r = call(op="off", confirmed=r["louder"])
    check("softer filters meanwhile: asked again, with the new figure", "40 dB" in r.get("confirm", "") and r["status"]["state"] == "running", r.get("confirm", "no question"))
    r = call(op="off", confirmed=r["louder"])
    check("confirmed", r["status"]["state"] == "stopped")
    on()
    app("reimport", "room", "/tmp/Room")
    says("the list shows the version that plays", app("list")[1], "version 1 of 2")


def leave_twice_is_harmless(run):
    """What an uninstaller does: run() must end with this result."""
    code, out = run()
    check("it works", code == 0, out)
    says("it says that the output is muted", out, "MUTED")
    check("players are on their normal output", default() == "speaker", default())
    is_level("muted, because the filters made it softer", "speaker", 50, True)
    check("nothing of us runs", not pids("easycamilla") and not pids("camilladsp"), f"{pids('easycamilla')} {pids('camilladsp')}")
    check("no start at login", not os.path.exists(HOME + "/.config/systemd/user/easycamilla.service"))


def service_file():
    """What "service install" writes. There is no systemd here."""
    os.makedirs(HOME + "/.config/systemd/user", exist_ok=True)
    open(HOME + "/.config/systemd/user/easycamilla.service", "w").write("[Service]\n")


def install_script_remove():
    prepare(speaker=50)
    here = "/tmp/unpacked"
    sh("cp", "-r", "/packaging", here)
    sh("cp", "/app/easycamilla", here)
    sh(here + "/install.sh")
    program = HOME + "/.local/bin/easycamilla"
    check("installed", os.path.exists(program))
    on()
    service_file()
    remove = lambda: (lambda r: (r.returncode, r.stdout + r.stderr))(sp.run([here + "/install.sh", "--remove"], capture_output=True, text=True, env=ENV))
    # Turning off fails: pactl is gone for a moment.
    os.makedirs("/tmp/broken")
    open("/tmp/broken/pactl", "w").write("#!/bin/sh\nexit 1\n")
    os.chmod("/tmp/broken/pactl", 0o755)
    stop("easycamilla", signal.SIGKILL)
    r = sp.run([here + "/install.sh", "--remove"], capture_output=True, text=True, env=dict(ENV, PATH="/tmp/broken:" + ENV["PATH"]))
    out = r.stdout + r.stderr
    check("off fails: the program stays", r.returncode != 0 and os.path.exists(program), out)
    says("and it says so", out, "NOT removed")
    check("but it no longer starts at login", not os.path.exists(HOME + "/.config/systemd/user/easycamilla.service"))
    on("start")
    service_file()
    leave_twice_is_harmless(remove)
    check("the program is gone", not os.path.exists(program))


def package_removal():
    """Runs as root: dpkg with our script, while a user is logged in."""
    import pwd, threading
    sh("rm", "-rf", "/run/user/1/easycamilla")
    for version in ("1", "2"):
        d = "/tmp/deb" + version
        os.makedirs(d + "/DEBIAN")
        os.makedirs(d + "/usr/bin")
        sh("cp", "/app/easycamilla", d + "/usr/bin/")
        sh("cp", "/packaging/pre-remove.sh", d + "/DEBIAN/prerm")
        os.chmod(d + "/DEBIAN/prerm", 0o755)
        open(d + "/DEBIAN/control", "w").write(f"Package: easycamilla\nVersion: {version}\nArchitecture: all\nMaintainer: x\nDescription: x\n")
        sh("dpkg-deb", "-Znone", "-b", d, d + ".deb")
    dpkg = lambda *a: (lambda r: (r.returncode, r.stdout + r.stderr))(sp.run(["dpkg", *a], capture_output=True, text=True, env=dict(ENV, PATH="/usr/sbin:/usr/bin:/sbin:/bin")))
    code, out = dpkg("-i", "/tmp/deb1.deb")
    check("installed", code == 0 and os.path.exists("/usr/bin/easycamilla"), out)
    # The session of the user is a child process, this one stays root.
    ENV["PATH"] = "/usr/bin:/bin"
    os.environ["PATH"] = ENV["PATH"]
    user = pwd.getpwnam("tester").pw_uid
    os.environ.pop("SUDO_USER", None)
    r, w = os.pipe()
    r2, w2 = os.pipe()
    if (child := os.fork()) == 0:
        os.setgid(user)
        os.setuid(user)
        prepare(speaker=50)
        on()
        service_file()
        os.write(w, b"1")
        os.read(r2, 1)  # after the upgrade
        check("an upgrade changes nothing", default() == VIRTUAL and bool(pids("camilladsp")), default())
        os.write(w, b"1")
        out = os.read(r2, 65536).decode()
        leave_twice_is_harmless(lambda: (int(out[0]), out[1:]))
        os._exit(bool(failed))
    os.read(r, 1)
    code, out = dpkg("-i", "/tmp/deb2.deb")
    check("upgraded", code == 0, out)
    os.write(w2, b"1")
    os.read(r, 1)
    code, out = dpkg("-r", "easycamilla")
    os.write(w2, (str(min(code, 9)) + out).encode())
    check("the session of the user", os.waitpid(child, 0)[1] == 0)
    check("the program is gone", not os.path.exists("/usr/bin/easycamilla"))
    # rpm gives a number: 1 is an upgrade.
    r = sp.run(["sh", "/packaging/pre-remove.sh", "1"], capture_output=True, text=True)
    check("rpm, upgrade: nothing", r.returncode == 0 and r.stdout == "", r.stdout)
    r = sp.run(["sh", "/packaging/pre-remove.sh", "0"], capture_output=True, text=True, env=dict(ENV, PATH="/usr/sbin:/usr/bin:/sbin:/bin"))
    check("a failure never stops the removal", r.returncode == 0 and "did not work" in r.stdout, r.stdout + r.stderr)


def engine_port():
    a = open(f"/proc/{pids('camilladsp')[0]}/cmdline").read().split("\0")
    return int(a[a.index("-p") + 1])


def other_program(*commands):
    """Connects to CamillaDSP as any program can, and sends commands. Returns the replies, or None if it is refused."""
    import asyncio, websockets

    async def talk():
        async with websockets.connect(f"ws://127.0.0.1:{engine_port()}", origin="https://evil.example", max_size=None) as w:
            replies = []
            for c in commands:
                await w.send(json.dumps(c))
                replies.append(await w.recv())
            return replies

    try:
        return asyncio.run(talk())
    except OSError:
        return None


FILE = {"devices": {"samplerate": 48000, "chunksize": 1024, "capture": {"type": "SignalGenerator", "channels": 2, "signal": {"type": "Sine", "freq": 440, "level": -20}},
                    "playback": {"type": "File", "channels": 2, "filename": HOME + "/notes.txt", "format": "S16_LE"}}}


def port_is_closed():
    prepare(speaker=50)
    on()
    open(HOME + "/notes.txt", "w").write("my notes")
    check("another program is refused", other_program("GetVersion") is None)
    check("and cannot change the sound or write a file", other_program({"SetConfig": json.dumps(FILE)}) is None)
    time.sleep(1.5)
    check("the file is as it was", open(HOME + "/notes.txt").read() == "my notes")
    check("the program knows that it is closed", call(op="status")["status"].get("open", "") == "")
    out = app("status")[1]
    check("nothing to report", "NOTE" not in out, out)
    r = sp.run(["/app/session.test", "-test.run", "Seal", "-test.v"], capture_output=True, text=True)
    check("the unit tests of the closing ran, and none was skipped", r.returncode == 0 and "--- PASS: TestSeal" in r.stdout and "SKIP" not in r.stdout, r.stdout + r.stderr)
    says("doctor", app("doctor")[1], "ok       CamillaDSP is closed to other programs")
    first = pids("camilladsp")
    stop("camilladsp", signal.SIGKILL)
    check("a crash of the engine: the filters come back", wait(lambda: pids("camilladsp") and pids("camilladsp") != first and "FILTERS ON" in app("status")[1]))
    check("closed again", other_program("GetVersion") is None)
    says("switching works", app("toggle")[1], "BYPASSED")


def port_cannot_be_closed():
    prepare(speaker=50)
    on()
    check("control: another program gets in", other_program("GetVersion") is not None)
    says("status says it", app("status")[1], "Other programs on this computer can control CamillaDSP", "FILTERS ON")
    says("doctor says it", app("doctor")[1], "no       CamillaDSP is closed to other programs", "This computer is ready")
    faders = lambda: [f["mute"] for f in json.loads(other_program("GetFaders")[0])["GetFaders"]["value"]][:3]
    other_program({"SetFaderMute": [2, False]})
    check("what it changes is repaired", wait(lambda: faders() == [False, False, True], 4), faders())


def port_was_used_before_it_closed():
    """A program that waits for the engine, and is faster than we are."""
    prepare(speaker=50)

    def intrude(times):
        """Gets in before we do, by stopping us for a moment."""
        seen, held = set(pids("camilladsp")), []
        names = lambda: {int(p): open(f"/proc/{p}/comm").read().strip() for p in os.listdir("/proc") if p.isdigit() and os.path.exists(f"/proc/{p}/comm")}
        end = time.time() + 15
        while len(held) < times and time.time() < end:
            try:
                now = names()
            except OSError:
                continue
            for engine in [p for p, n in now.items() if n == "camilladsp" and p not in seen]:
                daemon = [p for p, n in now.items() if n == "easycamilla"]
                for p in daemon:
                    os.kill(p, signal.SIGSTOP)
                seen.add(engine)
                a = open(f"/proc/{engine}/cmdline").read().split("\0")
                for _ in range(400):
                    try:
                        held.append(socket.create_connection(("127.0.0.1", int(a[a.index("-p") + 1])), timeout=1))
                        break
                    except OSError:
                        time.sleep(0.005)
                for p in daemon:
                    os.kill(p, signal.SIGCONT)
        time.sleep(3)
        os._exit(len(held))

    for times, works in ((1, True), (3, False)):
        if (child := os.fork()) == 0:
            intrude(times)
        time.sleep(0.3)
        code, out = app("-y", "apply", "room")
        got = os.waitstatus_to_exitcode(os.waitpid(child, 0)[1])
        check(f"control: it was faster {times} time(s)", got == times, got)
        if works:
            check("the engine started again, and the filters are on", code == 0 and "FILTERS ON" in out, out)
            check("closed to others", other_program("GetVersion") is None)
            app("-y", "off")
            time.sleep(0.5)
        else:
            check("every time: the filters stay off, with the reason", code == 1 and "another program connected" in out, out)
            check("the sound is on its normal output", default() == "speaker", default())


def sides(name):
    """The level of left and right of a device, in dBFS."""
    time.sleep(0.6)
    r = Recording(name)
    time.sleep(0.5)
    r.peaks()
    b = open(r.file, "rb").read()
    b = b[b.index(b"data") + 8 :]
    x = struct.unpack(f"<{len(b) // 4}f", b[: len(b) // 4 * 4])[-2 * 9600 :]
    return [20 * math.log10(max(max(map(abs, x[i::2])), 1e-6)) for i in (0, 1)]


def wav_filters_without_a_yml():
    """One tap per side: -10 dB for one.wav, and -20 dB for two.wav."""
    audio.start()
    sink("speaker", 100, audible=True)
    prepare("speaker")
    tone()
    export("/tmp/w", 10 ** -0.5)
    export("/tmp/v", 0.1)
    one, two = "/tmp/w/one.wav", "/tmp/w/two.wav"
    os.rename("/tmp/w/x FL.wav", one)
    os.rename("/tmp/v/x FR.wav", two)
    before = [open(f, "rb").read() for f in (one, two)]

    def plays(what, left, right):
        on("-y", "apply", what)
        got = sides("speaker")
        check(f"{what}: {left} dB left and {right} dB right", abs(got[0] - left) < 0.3 and abs(got[1] - right) < 0.3, f"{got[0]:.1f} and {got[1]:.1f} dBFS")

    code, out = app("import", one, two, "none")
    says("the terminal asks for the left speaker", out, "1  one.wav", "2  two.wav")
    says("no answer: nothing is imported, and it says how a script answers", out, "nothing is imported", "-left <file>")
    code, out = app("-y", "import", one, two, "none")
    check("-y is no answer", code == 1, out)
    code, out = app("import", one, two, "asked", answer="2\n")
    check("answered: two.wav is left", code == 0, out)
    code, out = app("-left", "one.wav", "import", one, two, "flag")
    check("answered by a script: one.wav is left", code == 0, out)
    plays("asked", -26, -16)
    plays("flag", -16, -26)
    code, out = app("import", one, "single")
    says("one filter: asks if it is for both", out, "Use it for both sides?", "-both")
    check("and imports nothing", code == 1)
    app("import", one, "single", answer="y\n")
    plays("single", -16, -16)
    left = "/tmp/w/hall L.wav"
    os.rename(one, left)
    says("one side only is refused", app("-both", "import", left)[1], "left speaker only")
    os.rename(two, "/tmp/w/hall R.wav")
    code, out = app("import", left, "/tmp/w/hall R.wav")
    check("clear names: no question", code == 0 and "1 or 2" not in out, out)
    plays("hall", -16, -26)
    check("the files of the user are as they were", before == [open(f, "rb").read() for f in (left, "/tmp/w/hall R.wav")])
    check("the library has nothing else", "none" not in app("list")[1], app("list")[1])


def filters_at_another_rate():
    """Filters of 44.1 kHz on a system of 48 kHz: -10 dB left and -20 dB right, as they were made."""
    audio.start()
    sink("speaker", 100, audible=True)
    prepare("speaker")
    tone()
    export("/tmp/a", 10 ** -0.5)
    export("/tmp/b", 0.1)
    os.rename("/tmp/b/x FR.wav", "/tmp/a/x FR.wav")
    for side in ("FL", "FR"):
        f = f"/tmp/a/x {side}.wav"
        b = open(f, "rb").read().replace(struct.pack("<I", 48000), struct.pack("<I", 44100), 1)
        open(f, "wb").write(b)
        os.makedirs("/tmp/wild", exist_ok=True)
        open(f"/tmp/wild/[x]  a%2F\x1b[31m {side}.irs", "wb").write(b)
    for name, files in (("cavern", ["/tmp/a"]), ("wavs", sorted(glob.glob("/tmp/wild/*")))):
        code, out = app("import", *files, name)
        says(f"{name}: the import tells it", out, "converted from 44.1 to 48 kHz", "Imported")
        check(f"{name}: nothing for the terminal to obey", "\x1b" not in out, repr(out))
        on("-y", "apply", name)
        got = sides("speaker")
        check(f"{name}: -16 dB left and -26 dB right", abs(got[0] + 16) < 0.3 and abs(got[1] + 26) < 0.3, f"{got[0]:.1f} and {got[1]:.1f} dBFS")
        says(f"{name}: the list tells it", app("list")[1], "44100 Hz, also converted to 48000 Hz")


def text_file():
    """EQ filters from a text file: the recorded sound has the calculated gain, also at another sample rate."""
    audio.start()
    sink("speaker", 100, audible=True)
    prepare("speaker")
    tone()  # 1 kHz, -6 dBFS

    def write(name, text):
        open(f"/tmp/{name}.txt", "w").write(text)
        return f"/tmp/{name}.txt"

    def plays(what, left, right):
        got = sides("speaker")
        check(f"{what}: {left} dB left and {right} dB right", abs(got[0] - left) < 0.3 and abs(got[1] - right) < 0.3, f"{got[0]:.1f} and {got[1]:.1f} dBFS")

    desk = write("desk", "Dated: today\nPreamp: -3 dB\nChannel: L\nFilter 1: ON PK Fc 1000 Hz Gain -12 dB Q 1\nChannel: R\nFilter 2: ON PK Fc 1000 Hz Gain -6 dB Q 1\n")
    code, out = app("import", desk)
    check("imported, without a question", code == 0, out)
    says("the line without a filter is named", out, "Line 1: Dated: today")
    on("-y", "apply", "desk")
    plays("48 kHz", -21, -15)
    app("-y", "off")
    sh("pw-metadata", "-n", "settings", "0", "clock.force-rate", "96000")
    time.sleep(0.5)
    on("start")
    made = sorted(f.split("/")[-2] for f in glob.glob(HOME + "/.local/share/easycamilla/profiles/desk/v1/*/filters.yml"))
    check("the filters were made for 96 kHz too", made == ["48000", "96000"], made)
    plays("96 kHz", -21, -15)
    app("-y", "off")
    sh("pw-metadata", "-n", "settings", "0", "clock.force-rate", "0")
    time.sleep(0.5)
    app("import", write("curve", "Channel: L\nGraphicEQ: 100 0; 1000 -10; 10000 0\nChannel: R\nGraphicEQ: 100 -4; 10000 -4"))
    on("-y", "apply", "curve")
    plays("a curve", -16, -10)
    # Never louder than the original sound, whatever the file asks.
    app("import", write("loud", "Preamp: 30 dB\n"))
    on("-y", "apply", "loud")
    plays("a preamp of +30 dB", -6, -6)
    app("import", write("boost", "Filter: ON PK Fc 1000 Hz Gain 30 dB Q 1\n"))
    on("-y", "apply", "boost")
    plays("a boost of 30 dB", -6, -6)
    app("toggle")
    bypassed = max(sides("speaker"))
    check("bypass is not louder than the original", bypassed < -5.7, f"{bypassed:.1f} dBFS")
    code, out = app("import", write("bad", "Preamp: -3 dB\nCopy: L=R\n"))
    says("what we cannot do is refused, with the line", out, "line 2", "Copy")
    check("and not imported", code == 1 and "bad" not in app("list")[1])


def two_text_files():
    """One text file per speaker: each side gets its own gain, whatever the order of the files, also at another rate."""
    audio.start()
    sink("speaker", 100, audible=True)
    prepare("speaker")
    tone()  # 1 kHz, -6 dBFS
    os.makedirs("/tmp/rew")

    def write(name, gain):
        open("/tmp/rew/" + name, "w").write(f"Room EQ V5.31.3\nFilter  1: ON  PK       Fc    1000 Hz  Gain  {gain} dB  Q 1.000\n")
        return "/tmp/rew/" + name

    def plays(what, left, right):
        got = sides("speaker")
        check(f"{what}: {left} dB left and {right} dB right", abs(got[0] - left) < 0.3 and abs(got[1] - right) < 0.3, f"{got[0]:.1f} and {got[1]:.1f} dBFS")

    left, right, one, two = write("desk left.txt", "-12.0"), write("desk right.txt", " -4.0"), write("one.txt", "-12.0"), write("two.txt", " -4.0")
    says("one of the two is refused", app("import", left)[1], "left speaker only")
    code, out = app("import", right, left, "desk")
    check("the wrong order: no question", code == 0 and "1 or 2" not in out, out)
    says("the terminal tells the sides", out, "Left: desk left.txt", "Right: desk right.txt")
    on("-y", "apply", "desk")
    plays("the wrong order", -18, -10)
    code, out = app("-y", "import", one, two, "asked")
    check("unclear names: -y is no answer", code == 1 and "nothing is imported" in out, out)
    code, out = app("-left", "two.txt", "import", one, two, "asked")
    check("answered: two.txt is left", code == 0, out)
    on("-y", "apply", "asked")
    plays("the answer", -10, -18)
    app("-y", "off")
    sh("pw-metadata", "-n", "settings", "0", "clock.force-rate", "96000")
    time.sleep(0.5)
    on("start")
    plays("the answer, at 96 kHz", -10, -18)
    app("-y", "off")
    sh("pw-metadata", "-n", "settings", "0", "clock.force-rate", "0")
    time.sleep(0.5)
    open("/tmp/rew/main.txt", "w").write("Preamp: -1 dB\nChannel: L\nInclude: one.txt\nChannel: R\nInclude: two.txt\n")
    code, out = app("import", "/tmp/rew/main.txt", "main")
    says("the terminal tells what is included", out, "with one.txt", "with two.txt", "Line 1 of two.txt: Room EQ V5.31.3")
    on("-y", "apply", "main")
    plays("a file that includes both", -19, -11)


def force_rate(rate):
    sh("pw-metadata", "-n", "settings", "0", "clock.force-rate", str(rate))
    time.sleep(0.5)


def boost_above_24_khz():
    """A correction at 96 kHz that is lowered by 30 dB, for a boost that 48 kHz does not have."""
    audio.start()
    sink("speaker", 50, audible=True)
    prepare("speaker")
    force_rate(96000)
    open("/tmp/up.txt", "w").write("GraphicEQ: 20 0; 23900 0; 30000 30; 48000 30\n")
    app("import", "/tmp/up.txt")
    on("-y", "apply", "up")
    tone()
    return max(sides("speaker"))


def same_sound(name, before, held):
    """The filters come on by themselves, as loud as before. held: the status says so."""
    check(f"{name}: the filters are on", wait(lambda: default() == VIRTUAL, 30))
    time.sleep(1)
    now, out = max(sides("speaker")), app("status")[1]
    check(f"{name}: as loud as before", abs(now - before) < 1, f"{before:.1f} -> {now:.1f} dBFS, output {level('speaker')}")
    check(f"{name}: the status says {'that it is held' if held else 'nothing'}", bool(re.search("kept (29|30) dB softer", out)) == held, out)


def login_at(rate):
    stop("easycamilla", signal.SIGTERM)
    force_rate(rate)
    login()


def login_at_another_rate():
    """An automatic start is never louder than what played last, whatever the sample rate does."""
    before = boost_above_24_khz()
    login_at(96000)
    same_sound("control, the same rate", before, False)
    login_at(0)
    same_sound("the rate went down", before, True)
    login_at(0)
    same_sound("once more", before, True)
    login_at(96000)
    same_sound("the rate went up", before, False)
    login_at(0)
    same_sound("and down again", before, True)
    says("off: the real figure", app("off", answer="n\n")[1], "about 30 dB louder")
    code, out = app("start", answer="n\n")
    says("start ends it, after the real figure", out, "dB louder than now")
    check("and that is 29 or 30 dB", "about 29 dB" in out or "about 30 dB" in out, out)
    same_sound("no answer", before, True)
    on("-y", "start")
    now, out = max(sides("speaker")), app("status")[1]
    check("confirmed: the normal level", abs(now - before - 30) < 1 and "softer" not in out, f"{before:.1f} -> {now:.1f} dBFS, {out}")
    login_at(0)
    same_sound("the next login keeps that", now, False)


def pipewire_restart_at_another_rate():
    """The forced rate is gone after a restart. Also with a state of a version that stored no level."""
    before = boost_above_24_khz()
    audio.restart()
    sink("speaker", 50, audible=True)  # the only output, so the default one
    tone()
    same_sound("a restart of PipeWire", before, True)
    login_at(96000)
    same_sound("back at 96 kHz", before, False)
    stop("easycamilla", signal.SIGTERM)
    state = json.load(open(STATE + "/active.json"))
    check("control: the state has a level", abs(state.pop("level", 0) + 30) < 1, state)
    json.dump(state, open(STATE + "/active.json", "w"))
    force_rate(0)
    login()
    same_sound("a state without a level", before, True)


def off_while_it_waits(last, rate, *then):
    """The DAC is unplugged at login. The filters wait, and are turned off. Then the DAC is back, as it was."""
    audio.start()
    sink("other", 50)
    sink("dac", 50, audible=True)
    prepare("dac")
    force_rate(rate)
    open("/tmp/up.txt", "w").write("GraphicEQ: 20 0; 23900 0; 30000 30; 48000 30\n")
    app("import", "/tmp/up.txt")
    on("-y", "apply", last)
    player = tone()
    before = max(sides("dac"))
    player.kill()
    stop("easycamilla", signal.SIGTERM)
    audio.restart()
    sink("other", 50)
    login()
    check("the filters wait", wait(lambda: "aiting for the output" in app("status")[1]), app("status")[1])
    app("off")
    sink("dac", audible=True)
    check("the DAC is back, not muted", wait(lambda: level("dac") == (50, False)), level("dac"))
    code, out = app(*then, answer="n\n")
    says("it asks, with the real figure", out, "30 dB louder than the filters were the last time" if rate == 0 else "29 dB louder than the filters were the last time")
    check("no answer: nothing is turned on", code == 1 and default() != VIRTUAL, out)
    on("-y", *then)
    tone()
    now = max(sides("dac"))
    check("the figure is right", abs(now - before - (30 if rate == 0 else 29)) < 1.5, f"{before:.1f} -> {now:.1f} dBFS")


def off_while_waiting():
    off_while_it_waits("up", 96000, "start")


def off_while_waiting_other_profile():
    off_while_it_waits("soft", 0, "apply", "room")


def chosen_output_is_gone():
    """As on a laptop with something in the headphone jack: the speaker does not exist then."""
    audio.start()
    sink("speaker", 50, audible=True)
    prepare("speaker")
    on("-y", "apply", "soft")
    app("off", answer="y\n")
    sink("headphones", 30, audible=True)
    unplug("speaker")
    check("players moved", wait(lambda: default() == "headphones"), default())
    offer = "speaker is not connected. Your sound now goes to headphones Audio/Sink sink. Use the filters there?"
    code, out = app("start", answer="n\n")
    says("it offers the other output", out, offer)
    check("after a no: nothing changes", code == 1 and default() == "headphones" and level("headphones") == (30, False), out)
    code, out = app("start", answer="y\n")
    says("it offers it again", out, offer)
    check("after a yes: on", code == 0 and default() == VIRTUAL, out)
    check("as loud as it was set", level("headphones") == (30, False), level("headphones"))
    tone()
    check("the filters play there", max(sides("headphones")) > -80, sides("headphones"))


def confirmed_off_asks_nothing_later():
    """The user agreed to the original sound, and heard it. Then no profile is louder than that."""
    before = boost_above_24_khz()
    code, out = app("off", answer="y\n")
    says("off asks", out, "about 30 dB louder")
    force_rate(0)
    on("start")
    now = max(sides("speaker"))
    check("the control: this start is louder than the filters were", now - before > 25, f"{before:.1f} -> {now:.1f} dBFS")
    login_at(0)
    same_sound("a login after that", now, False)


def hostile_export():
    """An export that names a device, and one with names that a terminal would obey."""
    audio.start()
    sink("speaker", 50)
    prepare("speaker")

    def changed(folder, old, new):
        export(folder, 0.5)
        text = open(folder + "/x.yml").read()
        open(folder + "/x.yml", "w").write(text.replace(old, new))
        return folder

    start = time.time()
    code, out = app("check", changed("/tmp/zero", "x FL.wav", "/dev/zero"))
    check("a device as a WAV file is refused at once", code == 1 and "full path" in out and time.time() - start < 3, f"{time.time() - start:.1f} s, {out}")
    wild = changed("/tmp/wild", "FL:\n", '"a\\e[31mRED":\n')
    text = open(wild + "/x.yml").read()
    open(wild + "/x.yml", "w").write(text.replace("[FL]", '["a\\e[31mRED"]'))
    for command in ("check", "import"):
        code, out = app(command, wild)
        check(f"{command}: nothing for the terminal to obey", code == 0 and "\x1b" not in out, repr(out))
    code, out = app("import", changed("/tmp/gone", "filename: x FL.wav", 'filename: "a\\e[31mRED.wav"'))
    check("an error: nothing for the terminal to obey", code == 1 and "\x1b" not in out, repr(out))
    code, out = app("-both", "check", "/tmp/Room")
    says("an answer without a question", out, "nothing to answer")


CASES = {f.__name__.replace("_", "-"): f for f in (  # the slow ones first
    pipewire_away_for_long, nothing_loud_is_heard, the_figure_is_what_you_hear, wav_filters_without_a_yml, text_file, two_text_files, hostile_export, login_at_another_rate, off_while_waiting, off_while_waiting_other_profile, chosen_output_is_gone, confirmed_off_asks_nothing_later, pipewire_restart_at_another_rate, filters_at_another_rate, returning_device_is_not_loud, old_background_process, login_while_music_plays, login_on_a_new_output,
    mute_survives_a_restart_of_pipewire, crash_loop,
    package_removal, install_script_remove, pipewire_restart, pipewire_restart_late_device, login_keeps_the_volume, device_returns_louder,
    off_returns_to_the_chosen_output, off_to_a_louder_device, crash_after_a_change_of_output, mute_survives_a_change_of_output,
    start_on_a_louder_output, silence_is_explained, name_with_an_accent, matching_off_asks, waiting_for_the_output, later_mute_of_the_user,
    surround_is_refused, unmute_while_waiting_holds, confirmation_is_for_one_figure, port_is_closed, port_cannot_be_closed, port_was_used_before_it_closed)}

if __name__ == "__main__":
    if len(sys.argv) == 1:
        print("\n".join(CASES))
        sys.exit()
    CASES[sys.argv[1]]()
    sys.exit(bool(failed))
