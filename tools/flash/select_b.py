#!/usr/bin/env python3
"""Make the next boot take slot B, where Alpine lives.

This is the one-shot payload the unit needs on every cold boot: the loader always starts on
slot A (stock), and `fastboot set_active b` answers OKAY without doing anything on this unit.
The payload is uploaded the same way an image is - through the BL2 preloader over USB serial -
and then a plain `fastboot reboot` boots slot B.

usage: select_b.py [payload]

Default payload: /home/krivoboba/uboot-out/select-b.img
"""
import concurrent.futures
import pathlib
import subprocess
import sys
import threading
import time

sys.path.insert(0, '/home/krivoboba/echo/firebreak')
from firebreak.mediatek import bl2  # noqa: E402

PAYLOAD = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else '/home/krivoboba/uboot-out/select-b.img')


def log(*a):
    print(*a, flush=True)


def fb(*args, timeout=120):
    r = subprocess.run(['fastboot', *args], capture_output=True, text=True, timeout=timeout)
    log("fastboot %s -> rc=%d %s %s" % (' '.join(args), r.returncode, r.stdout.strip(), r.stderr.strip()))
    return r.returncode == 0


def main():
    if not PAYLOAD.exists():
        log("no such payload:", PAYLOAD)
        return 1
    data = PAYLOAD.read_bytes()
    log("payload:", PAYLOAD, len(data), "bytes")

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
    log("payload uploaded")

    # Give the loader a moment to settle, then boot.
    time.sleep(3)
    for _ in range(20):
        r = subprocess.run(['fastboot', 'devices'], capture_output=True, text=True, timeout=20)
        if r.stdout.strip():
            log("fastboot device:", r.stdout.strip().split()[0])
            fb('reboot')
            return 0
        time.sleep(2)
    log("no fastboot device; the payload may boot on its own")
    return 0


if __name__ == '__main__':
    sys.exit(main())
