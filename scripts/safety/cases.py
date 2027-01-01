"""The cases of scripts/safety_test.sh. Runs inside the container.

Usage: cases.py <case>, or without a case: list them.
"""
import glob, json, os, re, signal, socket, struct, subprocess as sp, sys, time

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
        for p in reversed(self.procs):
            p.terminate()
            p.wait()
        time.sleep(0.3)
        self.start()


audio = Audio()


def sink(name, percent=None, mute=False, channels="front-left,front-right", description=None):
    args = ["sink_name=" + name, "rate=48000", f"channels={channels.count(',') + 1}", "channel_map=" + channels]
    if description:
        args.append("sink_properties=node.description=\"" + description.replace(" ", "\\ ") + "\"")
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
    audio.start()
    for name, v in outputs.items():
        sink(name, *(v if isinstance(v, tuple) else (v,)))
    first = next(iter(outputs))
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
    s.sendall(json.dumps(q).encode())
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


def login_keeps_the_volume():
    prepare("dac", speaker=10, dac=50)
    sh("pactl", "set-default-sink", "dac")
    on()
    for i in (1, 2):
        stop("easycamilla", signal.SIGTERM)
        sh("pactl", "set-default-sink", "speaker")
        daemon = sp.Popen(["easycamilla", "daemon"], env=ENV, stdout=sp.DEVNULL, stderr=sp.DEVNULL)
        check(f"login {i}: the filters are on", wait(lambda: default() == VIRTUAL))
        is_level(f"login {i}: the softer default output changes nothing", "dac", 50)
    daemon.terminate()
    daemon.wait()
    put("dac", 90)
    sp.Popen(["easycamilla", "daemon"], env=ENV, stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    wait(lambda: default() == VIRTUAL)
    is_level("login, the device was reset to 90%", "dac", 50)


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
        check(f"round {i}: muted as soon as it appears", loud < 0.15, f"{loud * 1000:.0f} ms audible")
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
    os.remove(HOME + "/.config/systemd/user/easycamilla.service")  # start would need systemd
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
    out = app("status")[1]
    check("nothing to report", "NOTE" not in out, out)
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


CASES = {f.__name__.replace("_", "-"): f for f in (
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
