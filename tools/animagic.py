#!/usr/bin/env python3
"""Play an Amazon animagic LED animation on the Echo Dot 5 ring.

Format (big-endian):
    "animagictotl" + u32 frame count
    elements:  tag(4) + payload
        "fram" + u32 duration_ms + 36 bytes (12 segments x RGB)
        "loop" + nothing            -> loop point
"""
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
            # unknown tag: stop rather than desynchronise
            break
    return count, frames, loop_at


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
    path = sys.argv[1]
    once = "--once" in sys.argv
    count, frames, loop_at = parse(path)
    print("frames %d (header %d), loop at %d" % (len(frames), count, loop_at))
    while True:
        for k, (dur, rgb) in enumerate(frames):
            show(rgb)
            time.sleep(max(dur, 1) / 1000.0)
        if once:
            break


if __name__ == "__main__":
    main()
