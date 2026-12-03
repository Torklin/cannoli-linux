#!/usr/bin/env python3
"""Acoustic tap detection for the Echo Dot 5 (cannoli).

A tap on the enclosure is a sharp, broadband transient; the microphone array hears it
clearly (peaks around 10-20k against a noise floor of a few hundred). Speech and music
are harmonic, so the high-frequency energy ratio tells them apart from a knock.

Configuration comes from the environment, which /etc/tap-start.sh fills from
/etc/tapd.conf:

    TAP_DEV        capture device        (default hw:0,8, the 4-channel mic array)
    TAP_ACTION     shell command to run on a tap; when empty a tap toggles the mute
    TAP_SPK_NUMID  the Speaker Volume control (default 74)
    TAP_SPK_ON     its "unmuted" value     (default 176 = -12 dB)
    TAP_PEAK       peak threshold          (default 6000)
"""

import array
import math
import os
import subprocess
import time

DEV = os.environ.get("TAP_DEV", "hw:0,8")
RATE = 48000
CH = 4
WIN = RATE // 100                      # 10 ms
SPK = int(os.environ.get("TAP_SPK_NUMID", "74"))
SPK_ON = int(os.environ.get("TAP_SPK_ON", "176"))
ACTION = os.environ.get("TAP_ACTION", "")
PEAK_MIN = int(os.environ.get("TAP_PEAK", "6000"))


def amixer(value):
    subprocess.run(["amixer", "-c", "0", "cset", "numid=%d" % SPK, str(value)],
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def capture():
    """arecord on the mic array, retried until the card is ready."""
    while True:
        p = subprocess.Popen(["arecord", "-D", DEV, "-f", "S16_LE", "-c", str(CH),
                              "-r", str(RATE), "-t", "raw"],
                             stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                             bufsize=0)
        yield p
        p.wait()
        print("tapd: capture ended, retrying in 2 s", flush=True)
        time.sleep(2)


def main():
    print("tapd: listening on %s (tap %s)"
          % (DEV, "runs: " + ACTION if ACTION else "toggles the speaker mute"), flush=True)

    blocksize = WIN * CH * 2
    buf = b""
    prev = 0.0
    last_hit = 0.0
    muted = False

    for p in capture():
        while True:
            chunk = p.stdout.read(blocksize)
            if not chunk:
                break
            buf += chunk
            while len(buf) >= blocksize:
                data, buf = buf[:blocksize], buf[blocksize:]
                a = array.array("h")
                a.frombytes(data)

                peak = max(abs(min(a)), abs(max(a)))
                energy = sum(x * x for x in a)
                if energy == 0:
                    continue
                rms = math.sqrt(energy / len(a))
                hf = 0
                prev_sample = a[0]
                for sample in a:
                    d = sample - prev_sample
                    hf += d * d
                    prev_sample = sample
                hf_ratio = hf / energy

                now = time.time()
                if (peak > PEAK_MIN and rms > max(400.0, prev * 5.0)
                        and hf_ratio > 0.25 and now - last_hit > 0.4):
                    last_hit = now
                    if ACTION:
                        subprocess.Popen(ACTION, shell=True)
                        print("tapd: tap peak=%d hf=%.2f -> action" % (peak, hf_ratio),
                              flush=True)
                    else:
                        muted = not muted
                        amixer(0 if muted else SPK_ON)
                        print("tapd: tap peak=%d hf=%.2f -> %s"
                              % (peak, hf_ratio, "muted" if muted else "unmuted"),
                              flush=True)
                else:
                    prev = prev * 0.85 + rms * 0.15


if __name__ == "__main__":
    main()
