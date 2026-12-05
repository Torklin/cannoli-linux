#!/usr/bin/env python3
"""ringd - drive the LED ring from the unit's own inputs, the way Fire OS does.

Inputs (evdev, 32-bit struct input_event):
    event3  gpio-keys          volume up 115 / volume down 114 / action 138
    event1  gpio-privacy-state mute switch, EV_SW code 14
    event2  gpio-privacy-button mute button, key 113

Behaviour, after the stock unit:
    mute on      -> the ring goes solid red
    mute off     -> the ring goes quiet
    volume up    -> volume_step-NN, played once, then the ring blanks
    volume down  -> the same, downwards

Only animtool is ever killed, and only by matching its command line; an earlier
version killed the PID stored in a file, and once that PID had been reused the audio
pipeline died with it.
"""
import fcntl
import os
import select
import struct
import subprocess
import sys
import time

EV = struct.Struct("<iiHHi")  # struct input_event on 32-bit ARM

KEYS = {114: "down", 115: "up", 138: "action"}

RING = "/usr/local/bin/ringplay"
LOG = "/tmp/ringd.log"
LEVEL_FILE = "/tmp/ring.level"
MAX_LEVEL = 30

EVIOCGSW = 0x8004451B  # _IOR('E', 0x1b, unsigned long), 32-bit
SW_MUTE_DEVICE = 14  # observed on this unit (EV_SW code 14)


def log(msg):
    with open(LOG, "a") as f:
        f.write("%s %s\n" % (time.strftime("%F %T"), msg))


def _cmdline(pid):
    try:
        with open("/proc/%s/cmdline" % pid, "rb") as f:
            return f.read().replace(b"\0", b" ").decode("utf-8", "replace")
    except OSError:
        return ""


def stop_player():
    """Stop the animation player, whichever process it is."""
    for pid in os.listdir("/proc"):
        if not pid.isdigit():
            continue
        if "/animtool " in _cmdline(pid):
            try:
                os.kill(int(pid), 15)
            except OSError:
                pass


def play(anim, once=False):
    stop_player()
    cmd = [RING, anim]
    if once:
        cmd.append("--once")
    try:
        subprocess.Popen(cmd, stdout=subprocess.DEVNULL,
                         stderr=subprocess.DEVNULL, start_new_session=True)
        log("play %s%s" % (anim, " once" if once else ""))
    except Exception as e:
        log("play %s failed: %s" % (anim, e))


def solid(r, g, b):
    stop_player()
    for n in range(12):
        for attr, val in (("color", "%d %d %d" % (r, g, b)), ("brightness", "255")):
            try:
                with open("/sys/class/leds/lp5036:ledmod_%d/%s" % (n, attr), "w") as f:
                    f.write(val)
            except OSError:
                pass
    log("solid %d %d %d" % (r, g, b))


def level():
    try:
        with open(LEVEL_FILE) as f:
            return int(f.read().strip())
    except Exception:
        return 15


def set_level(v):
    v = max(0, min(MAX_LEVEL, v))
    with open(LEVEL_FILE, "w") as f:
        f.write(str(v))
    return v


def volume(delta):
    v = set_level(level() + delta)
    # stock ships volume_step-01 .. volume_step-30, zero padded, one per step
    play("volume_step-%02d" % v, once=True)
    log("volume %d/30" % v)


def mute_initial():
    """Read the switch bitmap; bit SW_MUTE_DEVICE is the microphone kill switch."""
    try:
        fd = os.open("/dev/input/event1", os.O_RDONLY | os.O_NONBLOCK)
        buf = bytearray(4)
        fcntl.ioctl(fd, EVIOCGSW, buf, True)
        os.close(fd)
        bits = int.from_bytes(buf, "little")
        return bool(bits & (1 << SW_MUTE_DEVICE))
    except Exception as e:
        log("mute read: %s" % e)
        return False


def main():
    fds = {}
    for p in ("/dev/input/event3", "/dev/input/event1", "/dev/input/event2"):
        try:
            fds[os.open(p, os.O_RDONLY | os.O_NONBLOCK)] = p
        except OSError as e:
            log("open %s: %s" % (p, e))
    if not fds:
        log("no input devices")
        return 1
    log("watching %s" % ", ".join(fds.values()))

    muted = mute_initial()
    log("mute initially %s" % muted)
    if muted:
        solid(255, 0, 0)

    pending = None  # volume key held: coalesce presses into one animation
    while True:
        r, _, _ = select.select(list(fds), [], [], 0.15)
        for fd in r:
            data = os.read(fd, EV.size * 64)
            for off in range(0, len(data) - EV.size + 1, EV.size):
                _, _, etype, code, value = EV.unpack_from(data, off)
                if etype == 5:  # EV_SW: the privacy switch
                    if code == SW_MUTE_DEVICE:
                        muted = bool(value)
                        if muted:
                            solid(255, 0, 0)
                        else:
                            solid(0, 0, 0)
                        log("mute %s" % muted)
                    continue
                if etype != 1:  # EV_KEY
                    continue
                name = KEYS.get(code)
                if value == 1 and name in ("up", "down"):
                    volume(+1 if name == "up" else -1)
                elif value == 1 and name == "action":
                    log("action key")
    return 0


if __name__ == "__main__":
    sys.exit(main())
