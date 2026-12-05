#!/usr/bin/env python3
"""Play an Amazon animagic LED animation on the Echo Dot 5 ring.

Format (big-endian):
    "animagictotl" + u32 frame count
    elements:  tag(4) + payload
        "fram" + u32 duration_ms + 36 bytes (12 segments x RGB)
        "loop" + nothing            -> loop point

Options:
    --once          play one pass instead of looping
    --hue DEG       rotate the hue of every pixel (0 keeps the stock palette)
    --sat F         multiply saturation (1.0 keeps it)
    --gain F        multiply value/brightness (1.0 keeps it)
    --set R G B     replace the palette with one flat colour, keeping brightness
"""
import colorsys
import os
import struct
import sys
import time

LEDS = "/sys/class/leds/lp5036:ledmod_%d/%s"
N = 12


def parse(path):
    d = open(path, "rb").read()
    if d[:12] != b"animagictotl":
        raise SystemExit("not an animagic file: %r" % d[:12])
    i = 12
    count = struct.unpack(">I", d[i:i + 4])[0]
    i += 4
    frames, loop_at = [], 0
    while i + 4 <= len(d):
        tag = d[i:i + 4]
        i += 4
        if tag == b"fram":
            dur = struct.unpack(">I", d[i:i + 4])[0]
            i += 4
            rgb = d[i:i + 36]
            i += 36
            frames.append((dur, rgb))
        elif tag == b"loop":
            loop_at = len(frames)
        else:
            break
    return count, frames, loop_at


def recolour(rgb, hue_deg, sat, gain, flat):
    out = bytearray(36)
    for n in range(N):
        r, g, b = rgb[3 * n], rgb[3 * n + 1], rgb[3 * n + 2]
        h, s, v = colorsys.rgb_to_hsv(r / 255.0, g / 255.0, b / 255.0)
        if flat is not None:
            fh, fs, _ = colorsys.rgb_to_hsv(flat[0] / 255.0, flat[1] / 255.0, flat[2] / 255.0)
            h, s = fh, min(1.0, s * 1.0)
        else:
            h = (h + hue_deg / 360.0) % 1.0
            s = max(0.0, min(1.0, s * sat))
        v = max(0.0, min(1.0, v * gain))
        r2, g2, b2 = colorsys.hsv_to_rgb(h, s, v)
        out[3 * n] = int(round(r2 * 255))
        out[3 * n + 1] = int(round(g2 * 255))
        out[3 * n + 2] = int(round(b2 * 255))
    return bytes(out)


def show(rgb):
    for n in range(N):
        r, g, b = rgb[3 * n], rgb[3 * n + 1], rgb[3 * n + 2]
        try:
            with open(LEDS % (n, "color"), "w") as f:
                f.write("%d %d %d" % (r, g, b))
            with open(LEDS % (n, "brightness"), "w") as f:
                f.write("255" if (r or g or b) else "0")
        except OSError:
            pass


def main():
    a = sys.argv[1:]
    path, once = None, False
    hue_deg, sat, gain, flat = 0.0, 1.0, 1.0, None
    i = 0
    while i < len(a):
        x = a[i]
        if x == "--once":
            once, i = True, i + 1
        elif x == "--hue":
            hue_deg, i = float(a[i + 1]), i + 2
        elif x == "--sat":
            sat, i = float(a[i + 1]), i + 2
        elif x == "--gain":
            gain, i = float(a[i + 1]), i + 2
        elif x == "--set":
            flat = (int(a[i + 1]), int(a[i + 2]), int(a[i + 3]))
            i += 4
        else:
            path, i = x, i + 1
    if not path:
        raise SystemExit("usage: animagic.py FILE [--once] [--hue DEG] [--sat F] [--gain F] [--set R G B]")
    count, frames, loop_at = parse(path)
    frames = [(d, recolour(rgb, hue_deg, sat, gain, flat)) for d, rgb in frames]
    print("frames %d (header %d), loop at %d, hue %g sat %g gain %g"
          % (len(frames), count, loop_at, hue_deg, sat, gain))
    while True:
        for dur, rgb in frames:
            show(rgb)
            time.sleep(max(dur, 1) / 1000.0)
        if once:
            break


if __name__ == "__main__":
    main()
