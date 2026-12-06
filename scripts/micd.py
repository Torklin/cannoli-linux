#!/usr/bin/env python3
"""micd - one capture, three jobs: taps, the wake word, and the voice-reactive ring.

The microphone array is exclusive, so everything that listens has to go through a single
process. This is that process:

    arecord hw:0,8 48 kHz 4ch
        РІвЂќСљРІвЂќР‚РІвЂќР‚ tap detection (a knock toggles the speaker mute)
        РІвЂќСљРІвЂќР‚РІвЂќР‚ channel 0 -> TCP to the wake-word host, which answers "WAKE"
        РІвЂќвЂќРІвЂќР‚РІвЂќР‚ ring: blue while the unit is "listening", filling with the voice

The listening window only opens on a wake word, which is the point: the stock unit is
dark until you say its name. `wake.sh` (chime + blue) runs on the wake event.
"""
import array
import math
import os
import select
import socket
import subprocess
import sys
import time

DEV = os.environ.get("MIC_DEV", "hw:0,8")
RATE = 48000
CH = 4
WIN = RATE // 100  # 10 ms

TAP_PEAK_MIN = int(os.environ.get("TAP_PEAK", "6000"))
TAP_ACTION = os.environ.get("TAP_ACTION", "")
SPK = int(os.environ.get("TAP_SPK_NUMID", "74"))
SPK_ON = int(os.environ.get("TAP_SPK_ON", "176"))

WW_HOST = os.environ.get("MIC_WW_HOST", "")
WW_PORT = int(os.environ.get("MIC_WW_PORT", "9999"))

VU = os.environ.get("TAP_VU", "") not in ("", "0")
VU_GATE = float(os.environ.get("TAP_VU_GATE", "60"))
VU_MAX = float(os.environ.get("TAP_VU_MAX", "900"))
VU_SEGMENTS = 12
VU_COLOUR = (0, 140, 255)

WAKE = os.environ.get("MIC_WAKE", "/tmp/wake.sh")
WINDOW_FILE = "/tmp/wake-until"
WINDOW_SECONDS = float(os.environ.get("MIC_WINDOW", "6"))

LEDS = "/sys/class/leds/lp5036:ledmod_%d/%s"

_vu_level = 0.0
_vu_last = 0.0


def log(msg):
    print("micd: " + msg, flush=True)


def players_running():
    """True while animtool paints the ring: it must not be fought over."""
    for pid in os.listdir("/proc"):
        if not pid.isdigit():
            continue
        try:
            with open("/proc/%s/cmdline" % pid, "rb") as f:
                if b"/animtool " in f.read().replace(b"\0", b" "):
                    return True
        except OSError:
            pass
    return False


def window_open():
    try:
        with open(WINDOW_FILE) as f:
            return time.time() < float(f.read().strip())
    except Exception:
        return False


def open_window(seconds=WINDOW_SECONDS):
    with open(WINDOW_FILE, "w") as f:
        f.write("%f" % (time.time() + seconds))


_painted = -1


def paint(level, colour=VU_COLOUR):
    global _painted
    n = int(round(level * VU_SEGMENTS))
    if n == _painted:
        return
    _painted = n
    r, g, b = colour
    for i in range(VU_SEGMENTS):
        on = i < n
        try:
            with open(LEDS % (i, "color"), "w") as f:
                f.write("%d %d %d" % ((r, g, b) if on else (0, 0, 0)))
            with open(LEDS % (i, "brightness"), "w") as f:
                f.write("255" if on else "0")
        except OSError:
            return


def vu(rms, muted):
    """Light a blue bar that follows the voice, but only while listening."""
    global _vu_level, _vu_last
    if not VU or muted or players_running():
        return
    if not window_open():
        if _vu_level:
            _vu_level = 0.0
            paint(0.0)
        return
    if rms < VU_GATE:
        target = 0.0
    else:
        target = min(1.0, (rms - VU_GATE) / (VU_MAX - VU_GATE)) ** 0.6
        # keep the window open while the person keeps talking
        open_window(WINDOW_SECONDS)
    _vu_level = max(target, _vu_level * 0.82)
    now = time.time()
    if now - _vu_last < 0.05:
        return
    _vu_last = now
    paint(_vu_level)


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
        log("capture ended, retrying in 2 s")
        time.sleep(2)


def wake_socket():
    if not WW_HOST:
        return None
    try:
        s = socket.create_connection((WW_HOST, WW_PORT), timeout=5)
        s.settimeout(0.5)
        log("wake stream to %s:%d" % (WW_HOST, WW_PORT))
        return s
    except OSError as e:
        log("wake stream: %s" % e)
        return None


def on_wake():
    log("WAKE")
    open_window()
    try:
        subprocess.Popen(["/bin/sh", WAKE], stdout=subprocess.DEVNULL,
                         stderr=subprocess.DEVNULL)
    except Exception as e:
        log("wake.sh: %s" % e)


def main():
    blocksize = WIN * CH * 2
    muted = False
    prev = 0.0
    last_hit = 0.0
    sock = wake_socket()
    sendbuf = bytearray()
    last_poll = 0.0

    log("listening on %s%s" % (DEV, "" if not VU else ", ring follows the voice"))
    for p in capture():
        while True:
            chunk = p.stdout.read(blocksize)
            if not chunk:
                break

            # channel 0 to the wake-word host, gathered into ~20 ms parcels
            a = array.array("h")
            a.frombytes(chunk)
            sendbuf += a[0::CH].tobytes()
            while len(sendbuf) >= 1920:
                if sock is None:
                    sendbuf = sendbuf[1920:]
                    continue
                try:
                    sock.sendall(bytes(sendbuf[:1920]))
                    sendbuf = sendbuf[1920:]
                except OSError:
                    sock = None
                    break

            # Poll for the answer at most ten times a second: recv() with a timeout on
            # every 10 ms block stalls the whole capture loop.
            if sock is not None and time.time() - last_poll > 0.1:
                last_poll = time.time()
                try:
                    r, _, _ = select.select([sock], [], [], 0)
                    if r:
                        data = sock.recv(64)
                        if not data:
                            sock = None
                        elif b"WAKE" in data:
                            on_wake()
                except OSError:
                    sock = None
            if sock is None and WW_HOST and int(time.time()) % 5 == 0:
                sock = wake_socket()

            # Work on every fourth sample: on this CPU a full pass over the block costs
            # more than the block lasts, and the capture then falls behind real time
            # (the stream arrived at 29k instead of 48k samples a second).
            s = a[::4]
            peak = max(abs(min(s)), abs(max(s)))
            energy = sum(x * x for x in s)
            if energy == 0:
                continue
            rms = math.sqrt(energy / len(s))
            hf_ratio = 0.0
            if peak > TAP_PEAK_MIN:
                hf = 0
                prev_sample = s[0]
                for sample in s:
                    d = sample - prev_sample
                    hf += d * d
                    prev_sample = sample
                hf_ratio = hf / energy

            if VU:
                vu(rms, muted)

            now = time.time()
            if (peak > TAP_PEAK_MIN and rms > max(400.0, prev * 5.0)
                    and hf_ratio > 0.25 and now - last_hit > 0.4):
                last_hit = now
                if TAP_ACTION:
                    subprocess.Popen(TAP_ACTION, shell=True)
                else:
                    muted = not muted
                    amixer(0 if muted else SPK_ON)
                log("tap peak=%d hf=%.2f -> %s"
                    % (peak, hf_ratio, "action" if TAP_ACTION else
                       ("muted" if muted else "unmuted")))
            prev = rms
    return 0


if __name__ == "__main__":
    sys.exit(main())
