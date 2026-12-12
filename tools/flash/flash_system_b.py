#!/usr/bin/env python3
"""Put the unit into fastboot and flash one image into system_b.

Reconstructed from the scripts that were in /tmp when the laptop rebooted: they were thin
wrappers over firebreak.mediatek.bl2, which is the module that actually talks to the BL2
preloader over USB serial. Everything below the wrapper is unchanged ground.

usage: flash_system_b.py <image> [logfile]

The unit must be powered off. The script waits for the preloader as power comes back, uploads
the access payload, waits for fastboot, writes the image, and reboots.
"""
import concurrent.futures
import pathlib
import subprocess
import sys
import threading
import time

sys.path.insert(0, '/home/krivoboba/echo/firebreak')
from firebreak.mediatek import bl2  # noqa: E402

ACCESS = pathlib.Path('/home/krivoboba/echo/cannoli-os-builder/work/bundle/access.img')
IMG = pathlib.Path(sys.argv[1])
LOG = open(sys.argv[2], 'w', buffering=1) if len(sys.argv) > 2 else sys.stdout


def log(*a):
    print(*a, file=LOG, flush=True)


def fb(*args, timeout=1800):
    started = time.time()
    r = subprocess.run(['fastboot', *args], capture_output=True, text=True, timeout=timeout)
    log("fastboot %s -> rc=%d %.1fs" % (' '.join(args[:3]), r.returncode, time.time() - started))
    if r.stdout.strip():
        log("  out:", r.stdout.strip()[-400:])
    if r.stderr.strip():
        log("  err:", r.stderr.strip()[-400:])
    return r.returncode == 0


def enter_fastboot():
    log("access payload:", ACCESS.stat().st_size, "bytes")
    data = ACCESS.read_bytes()
    try:
        input("Disconnect Echo power, then press Enter: ")
    except EOFError:
        log("no keyboard: listening for the preloader right away")
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        ready = threading.Event()
        fut = pool.submit(bl2.listen, seconds=300, ready=ready)
        ready.wait(5)
        log("listener ready, connect power now")
        with fut.result(timeout=320) as port:
            bl2.upload(port, data)
    log("access uploaded")
    for _ in range(40):
        r = subprocess.run(['fastboot', 'devices'], capture_output=True, text=True, timeout=20)
        if r.stdout.strip():
            return r.stdout.strip().split()[0]
        time.sleep(2)
    return None


def main():
    if not IMG.exists():
        log("no such image:", IMG)
        return 1
    log("image:", IMG, IMG.stat().st_size, "bytes")

    dev = enter_fastboot()
    log("fastboot device:", dev)
    if not dev:
        log("FAILED: no fastboot device")
        return 1

    # Four megabyte pieces are what this loader is happy with; a single big write trips the
    # watchdog. If the loader refuses the sparse flag, plain flash is the fallback.
    ok = fb('-S', '4M', 'flash', 'system_b', str(IMG))
    if not ok:
        log("sparse flash failed, retrying without it")
        ok = fb('flash', 'system_b', str(IMG))
    log("flash system_b:", "OK" if ok else "FAILED")

    if ok:
        fb('reboot')
    log("done")
    return 0 if ok else 1


if __name__ == '__main__':
    sys.exit(main())
