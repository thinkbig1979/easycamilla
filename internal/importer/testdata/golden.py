#!/usr/bin/env python3
"""Makes golden.json: what the filters of a text file must do, from scipy.

An independent way to the same result: the analog prototypes of the Audio EQ
Cookbook, through scipy.signal.bilinear. Needed only to make the file again.
"""
import json, math, os, re
import numpy as np
from scipy import signal

R2 = 1 / math.sqrt(2)


def width(bw, w):  # bandwidth in octaves to Q
    return 1 / (2 * math.sinh(math.log(2) / 2 * bw * w / math.sin(w)))


def shelf_q(s, g):  # slope to Q
    a = 10 ** (g / 40)
    return 1 / math.sqrt((a + 1 / a) * (1 / s - 1) + 2)


def h(kind, f, rate, z, q=R2, g=0.0, bw=None):
    w = 2 * math.pi * f / rate
    if bw:
        q = width(bw, w)
    a = 10 ** (g / 40)
    r = math.sqrt(a)
    num, den = {
        "PK": ([1, a / q, 1], [1, 1 / (a * q), 1]),
        "LP": ([1], [1, 1 / q, 1]),
        "HP": ([1, 0, 0], [1, 1 / q, 1]),
        "BP": ([1 / q, 0], [1, 1 / q, 1]),
        "NO": ([1, 0, 1], [1, 1 / q, 1]),
        "AP": ([1, -1 / q, 1], [1, 1 / q, 1]),
        "LS": ([a, a * r / q, a * a], [a, r / q, 1]),
        "HS": ([a * a, a * r / q, a], [1, r / q, a]),
    }[kind]
    b, c = signal.bilinear(num, den, fs=1 / (2 * math.tan(w / 2)))
    return signal.freqz(b, c, worN=z)[1]


def corner(kind, f, g, s):  # the centre of a shelf that is given by its corner
    k = 10 ** (abs(g) / 80 / s)
    return f * k if kind == "LS" else f / k


def q_slope(q, g):
    a = 10 ** (g / 40)
    return 1 / ((1 / q**2 - 2) / (a + 1 / a) + 1)


cases = [
    ("peak", "Filter 1: ON PK Fc 50.0 Hz Gain -10.0 dB Q 2.50", lambda r, w: h("PK", 50, r, w, 2.5, -10)),
    ("peak up, narrow and low", "Filter: ON PEQ Fc 20 Hz Gain 12 dB Q 10", lambda r, w: h("PK", 20, r, w, 10, 12)),
    ("peak high", "Filter  12: ON  Modal  Fc   15000 Hz  Gain   6.0 dB  Q  5.41  T60 target 100 ms", lambda r, w: h("PK", 15000, r, w, 5.41, 6)),
    ("peak, bandwidth", "Filter: ON PEQ Fc 1000 Hz Gain 9 dB BW Oct 0.5", lambda r, w: h("PK", 1000, r, w, g=9, bw=0.5)),
    ("peak, bandwidth, high", "Filter: ON PK Fc 12000 Hz Gain -9 dB BW Oct 1", lambda r, w: h("PK", 12000, r, w, g=-9, bw=1)),
    ("low-pass", "Filter: ON LP Fc 8000 Hz", lambda r, w: h("LP", 8000, r, w)),
    ("low-pass, Q", "Filter: ON LPQ Fc 10000 Hz Q 0.400", lambda r, w: h("LP", 10000, r, w, 0.4)),
    ("high-pass", "Filter: ON HP Fc 30.0 Hz", lambda r, w: h("HP", 30, r, w)),
    ("high-pass, Q", "Filter: ON HPQ Fc 20.0 Hz Q 0.500", lambda r, w: h("HP", 20, r, w, 0.5)),
    ("band-pass", "Filter: ON BP Fc 1000 Hz", lambda r, w: h("BP", 1000, r, w)),
    ("band-pass, Q", "Filter: ON BP Fc 1000 Hz Q 0.100", lambda r, w: h("BP", 1000, r, w, 0.1)),
    ("notch", "Filter: ON NO Fc 50 Hz", lambda r, w: h("NO", 50, r, w, 30)),
    ("notch, Q", "Filter: ON NO Fc 800 Hz Q 4", lambda r, w: h("NO", 800, r, w, 4)),
    ("all-pass", "Filter: ON AP Fc 900 Hz Q 0.707", lambda r, w: h("AP", 900, r, w, 0.707)),
    ("all-pass, bandwidth", "Filter: ON AP Fc 900 Hz BW Oct 2", lambda r, w: h("AP", 900, r, w, bw=2)),
    ("low shelf", "Filter: ON LS Fc 300 Hz Gain 5.0 dB", lambda r, w: h("LS", 300, r, w, shelf_q(0.9, 5), 5)),
    ("high shelf", "Filter: ON HS Fc 1000 Hz Gain -3.0 dB", lambda r, w: h("HS", 1000, r, w, shelf_q(0.9, -3), -3)),
    ("low shelf, centre, slope", "Filter: ON LSC 10.8 dB Fc 300 Hz Gain 5.0 dB", lambda r, w: h("LS", 300, r, w, shelf_q(0.9, 5), 5)),
    ("high shelf, centre, slope", "Filter: ON HSC 6 dB Fc 100 Hz Gain -6.0 dB", lambda r, w: h("HS", 100, r, w, shelf_q(0.5, -6), -6)),
    ("low shelf, centre, Q", "Filter: ON LSC Fc 105 Hz Gain 6.5 dB Q 0.70", lambda r, w: h("LS", 105, r, w, 0.7, 6.5)),
    ("high shelf, centre, Q", "Filter: ON HSC Fc 10000 Hz Gain -4 dB Q 0.70", lambda r, w: h("HS", 10000, r, w, 0.7, -4)),
    ("low shelf, corner 6", "Filter: ON LS 6dB Fc 50.0 Hz Gain 7.2 dB", lambda r, w: h("LS", corner("LS", 50, 7.2, 0.5), r, w, shelf_q(0.5, 7.2), 7.2)),
    ("low shelf, corner 12", "Filter: ON LS 12dB Fc 2000 Hz Gain -5.0 dB", lambda r, w: h("LS", corner("LS", 2000, -5, 1), r, w, shelf_q(1, -5), -5)),
    ("high shelf, corner 6", "Filter: ON HS 6 dB Fc 12000 Hz Gain 10.0 dB", lambda r, w: h("HS", corner("HS", 12000, 10, 0.5), r, w, shelf_q(0.5, 10), 10)),
    ("high shelf, corner 12", "Filter: ON HS 12 dB Fc 500 Hz Gain 5.0 dB", lambda r, w: h("HS", corner("HS", 500, 5, 1), r, w, shelf_q(1, 5), 5)),
    ("low shelf, corner, Q", "Filter: ON LS Fc 105 Hz Gain 5.5 dB Q 0.71", lambda r, w: h("LS", corner("LS", 105, 5.5, q_slope(0.71, 5.5)), r, w, 0.71, 5.5)),
    ("high shelf, corner, Q", "Filter: ON HS Fc 8000 Hz Gain -7 dB Q 0.5", lambda r, w: h("HS", corner("HS", 8000, -7, q_slope(0.5, -7)), r, w, 0.5, -7)),
    ("frequency with a thousands dot", "Filter: ON PK Fc 1.250 Hz Gain -4,5 dB Q 3,2", lambda r, w: h("PK", 1250, r, w, 3.2, -4.5)),
    ("preamps add up", "Preamp: -6.5 dB\nPreamp: +2 dB", lambda r, w: np.full(len(w), 10 ** (-4.5 / 20), complex)),
    ("together", "Preamp: 30 dB\nFilter: ON PK Fc 60 Hz Gain -12 dB Q 4\nFilter: ON PK Fc 60 Hz Gain 5 dB Q 1\nFilter: ON HS Fc 9000 Hz Gain 3 dB\nFilter: OFF PK Fc 100 Hz Gain 20 dB Q 1",
     lambda r, w: 10**1.5 * h("PK", 60, r, w, 4, -12) * h("PK", 60, r, w, 1, 5) * h("HS", 9000, r, w, shelf_q(0.9, 3), 3)),
]

HERE = os.path.dirname(os.path.abspath(__file__))


def whole_file(name):
    """A file of one of the programs, read in another way than the app does."""
    text = open(os.path.join(HERE, name), newline="").read()

    def response(rate, w):
        v = np.ones(len(w), complex)
        for m in re.finditer(r"^Preamp: (\S+) dB", text, re.M):
            v = v * 10 ** (float(m[1]) / 20)
        for m in re.finditer(r"^Filter +\d+: ON +(PK|LSC|HSC|LS|Modal) +Fc +(\S+) Hz +Gain +(\S+) dB(?: +Q +(\S+))?", text, re.M):
            f, g = float(m[2]), float(m[3])
            if m[2] == "1.250":  # Room EQ Wizard: 1250 with a dot for the thousands
                f = 1250
            kind = {"LSC": "LS", "HSC": "HS", "Modal": "PK"}.get(m[1], m[1])
            v = v * h(kind, f, rate, w, float(m[4]) if m[4] else shelf_q(0.9, g), g)
        return v

    return name, "file:" + name, response


cases += [whole_file("autoeq/HD 600 ParametricEQ.txt"), whole_file("rew-style.txt"), whole_file("rew-style left.txt"), whole_file("rew-style right.txt")]

out = []
for name, text, f in cases:
    for rate in (44100, 48000, 96000, 192000):
        freqs = np.round(np.concatenate([np.geomspace(3, 20000, 21), [50, 60, 1000]]), 3)
        v = f(rate, 2 * np.pi * freqs / rate)
        out.append({"name": name, "text": text, "rate": rate, "freq": freqs.tolist(), "re": [float(f"{x:.13g}") for x in v.real], "im": [float(f"{x:.13g}") for x in v.imag]})


def curve(text, rate, freqs):
    """The minimum-phase response of a GraphicEQ line, from a transform so large that its length does not matter."""
    points = sorted(tuple(map(float, p.split())) for p in text.split(":")[1].split(";") if p.strip())
    n = 1 << 22
    f = np.fft.rfftfreq(n, 1 / rate)
    x, y = np.log([a for a, _ in points]), [b for _, b in points]
    c = np.fft.irfft(np.interp(np.log(np.maximum(f, 1e-9)), x, y) * math.log(10) / 20, n)
    c[1 : n // 2] *= 2
    c[n // 2 + 1 :] = 0
    v = np.exp(np.fft.rfft(c, n))
    return np.interp(freqs, f, v.real) + 1j * np.interp(freqs, f, v.imag)


curves = [
    ("a curve of AutoEq", "file:autoeq/HD 600 GraphicEQ.txt", open(os.path.join(HERE, "autoeq/HD 600 GraphicEQ.txt")).read()),
    ("steep steps, up to +20 dB", *["GraphicEQ: 20 -16; 21 -12; 22.1 -8; 23.2 -4; 24.303 0; 25.5 4; 26.8 8; 28.1 12; 29.5 16; 31 20; 200 20; 400 12; 1000 0; 16000 -14"] * 2),
    ("steep below 20 Hz", *["GraphicEQ: 10 -40; 20 -16; 30 -6; 60 -12; 75 -3; 1000 -5; 20000 -11"] * 2),
]
for name, text, full in curves:
    for rate in (44100, 48000, 96000, 192000):
        freqs = np.round(np.geomspace(12, 20000, 40), 3)
        v = curve(full, rate, freqs)
        out.append({"name": name, "text": text, "rate": rate, "curve": True, "freq": freqs.tolist(), "re": [float(f"{x:.9g}") for x in v.real], "im": [float(f"{x:.9g}") for x in v.imag]})
with open(os.path.join(HERE, "golden.json"), "w") as o:
    o.write("[\n" + ",\n".join(json.dumps(c, separators=(",", ":")) for c in out) + "\n]\n")
