#!/usr/bin/env python3
"""Play what arecord is writing to /tmp/live.raw, a fraction of a second behind.

The capture path stays exactly the one that carries voice (arecord writing a file); only this
separate process feeds the speaker, so the AFE is never asked to do both through one pipe.
"""
import math
import os
import struct
import subprocess
import sys
import time

PATH = "/tmp/live.raw"
LEVEL_FILE = "/tmp/hfp_level"
RATE = 8000
OUT_RATE = 48000        # play at the speaker's native rate, so it does not fight PCM1 for the clock


def publish(value: float) -> None:
    try:
        with open(LEVEL_FILE, "w") as fh:
            fh.write("%.0f\n" % value)
    except OSError:
        pass


def main() -> int:
    for _ in range(100):
        if os.path.exists(PATH):
            break
        time.sleep(0.1)
    else:
        print("no capture file", file=sys.stderr)
        return 1

    player = subprocess.Popen(
        ["aplay", "-q", "-D", "speaker", "-f", "S16_LE", "-c2", "-r%d" % OUT_RATE,
         "-B", "800000", "-t", "raw"],
        stdin=subprocess.PIPE, stderr=subprocess.DEVNULL)
    pos = 0
    factor = OUT_RATE // RATE
    try:
        while player.poll() is None:
            size = os.path.getsize(PATH)
            if size > pos:
                with open(PATH, "rb") as fh:
                    fh.seek(pos)
                    data = fh.read(size - pos)
                pos = size
                n = len(data) // 2
                if n >= 2:
                    vals = struct.unpack("<%dh" % n, data[:n * 2])[0::2]
                    publish(math.sqrt(sum(v * v for v in vals) / len(vals)))
                    # stereo, upsampled by repetition: 8 kHz -> 48 kHz
                    out = []
                    for v in vals:
                        out.extend([v, v] * factor)
                    data = struct.pack("<%dh" % len(out), *out)
                try:
                    player.stdin.write(data)
                    player.stdin.flush()
                except (BrokenPipeError, ValueError):
                    break
            else:
                time.sleep(0.1)
    finally:
        try:
            player.stdin.close()
            player.wait(timeout=2)
        except Exception:
            player.kill()
    return 0


if __name__ == "__main__":
    sys.exit(main())
