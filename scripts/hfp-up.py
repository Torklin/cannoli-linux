#!/usr/bin/env python3
"""Uplink with half-duplex gating: microphones -> PCM1 playback, muted while the caller talks.

A speakerphone without echo cancellation feeds its own speaker back through the microphones and
the chip turns that into noise. The downlink player publishes the caller's level in /tmp/hfp_level;
this process keeps the microphones open only while that level is low.
"""
import math
import os
import struct
import subprocess
import sys
import time

RATE = 8000
LEVEL_FILE = "/tmp/hfp_level"
OPEN_BELOW = 700        # caller quieter than this: the microphones go through
HANGOVER = 4            # tenths of a second to stay open after the caller stops


def level() -> float:
    try:
        with open(LEVEL_FILE) as fh:
            return float(fh.read().strip() or 0)
    except (OSError, ValueError):
        return 0.0


def main() -> int:
    cap = subprocess.Popen(
        ["arecord", "-D", "hw:0,8", "-f", "S16_LE", "-c4", "-r%d" % RATE,
         "-B", "2000000", "-t", "raw"],
        stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    play = subprocess.Popen(
        ["aplay", "-q", "-D", "plughw:0,3", "-f", "S16_LE", "-c2", "-r%d" % RATE,
         "-B", "200000", "-t", "raw"],
        stdin=subprocess.PIPE, stderr=subprocess.DEVNULL)

    chunk = RATE // 10 * 4 * 2          # 0.1 s, 4 channels, 16 bit
    hang = 0
    try:
        while play.poll() is None:
            data = cap.stdout.read(chunk)
            if not data:
                break
            n = len(data) // 2
            vals = struct.unpack("<%dh" % n, data)
            # downmix 4 -> 2 (the first two microphones), and gate it
            left = vals[0::4]
            right = vals[1::4] if len(vals) > 1 else left
            if level() < OPEN_BELOW:
                hang = HANGOVER
            elif hang > 0:
                hang -= 1
            if hang > 0:
                out = []
                for a, b in zip(left, right):
                    out.append(a)
                    out.append(b)
            else:
                out = [0] * (2 * len(left))
            try:
                play.stdin.write(struct.pack("<%dh" % len(out), *out))
                play.stdin.flush()
            except (BrokenPipeError, ValueError):
                break
    finally:
        for p in (cap, play):
            try:
                p.kill()
            except OSError:
                pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
