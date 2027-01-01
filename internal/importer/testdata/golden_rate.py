#!/usr/bin/env python3
"""Makes golden_rate.json: filters, and what they must do after a conversion.

The expected response is that of the original at its own rate, from scipy. The
app may add one delay, the same for both sides.
"""
import json, os
import numpy as np
from scipy import signal

HERE = os.path.dirname(os.path.abspath(__file__))
out = []
for a, b in ((44100, 48000), (48000, 44100), (96000, 48000), (44100, 96000), (44100, 192000), (192000, 44100), (8000, 48000)):
    top = 0.9 * min(a, b) / 2
    sos = signal.butter(2, [60, 0.3 * a / 2], "bandpass", fs=a, output="sos")
    unit = np.zeros(1500)
    unit[0] = 1
    for name, h in (
        ("minimum phase", signal.sosfilt(sos, unit) * 1.7),
        ("linear phase", signal.firwin2(401, [0, 0.02, 0.1, 0.5, 1], [0.1, 1.5, 0.7, 1, 0.5])),
        ("one tap", np.array([0.5])),
    ):
        h = np.array([float(f"{x:.12g}") for x in h])
        f = np.round(np.geomspace(10, top, 30), 3)
        v = signal.freqz(h, worN=2 * np.pi * f / a)[1]
        out.append({"name": name, "from": a, "to": b, "taps": h.tolist(), "freq": f.tolist(), "re": v.real.tolist(), "im": v.imag.tolist()})
with open(os.path.join(HERE, "golden_rate.json"), "w") as o:
    o.write("[\n" + ",\n".join(json.dumps(c, separators=(",", ":")) for c in out) + "\n]\n")
