#!/usr/bin/env python3
"""Wake word server: corrected mic stream -> openWakeWord "alexa" -> ring + chime on the board."""
import os
import socket
import subprocess
import sys
import time

import numpy as np
from scipy.signal import resample_poly
import openwakeword
from openwakeword.model import Model

PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 9999
THRESHOLD = float(os.environ.get("WW_THRESHOLD", "0.5"))
BOARD = os.environ.get("WW_BOARD", "root@192.168.88.120")
KEY = os.environ.get("WW_KEY", "/home/krivoboba/boardkey")
WAKE = os.environ.get("WW_WAKE", "/tmp/wake.sh")

base = os.path.join(os.path.dirname(openwakeword.__file__), "resources", "models")
model = Model(wakeword_model_paths=[os.path.join(base, "alexa_v0.1.onnx")])
print("alexa loaded, port %d, threshold %.2f" % (PORT, THRESHOLD), flush=True)

srv = socket.socket()
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("0.0.0.0", PORT))
srv.listen(1)
conn, addr = srv.accept()
print("connected from", addr, flush=True)


def wake():
    """Tell the board. The answer goes back over the same socket, so the host needs no
    key to the board and the board decides what a wake event looks like."""
    try:
        conn.sendall(b"WAKE\n")
    except OSError:
        pass
    if os.environ.get("WW_SSH", "") not in ("", "0"):
        subprocess.Popen(["ssh", "-i", KEY, "-o", "StrictHostKeyChecking=no",
                          "-o", "UserKnownHostsFile=/dev/null", "-o", "BatchMode=yes",
                          BOARD, "sh " + WAKE],
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


raw_buf = np.zeros(0, dtype=np.float32)
out_buf = np.zeros(0, dtype=np.int16)
block = 0
last_hit = 0.0
above = 0
BLOCK = 3840

while True:
    data = conn.recv(8192)
    if not data:
        break
    chunk = np.frombuffer(data, dtype="<i2").astype(np.float32)
    raw_buf = np.concatenate((raw_buf, chunk))
    while len(raw_buf) >= BLOCK:
        seg, raw_buf = raw_buf[:BLOCK], raw_buf[BLOCK:]
        y = resample_poly(seg[::2], 1, 3)
        out_buf = np.concatenate((out_buf, np.clip(y, -32768, 32767).astype(np.int16)))
        while len(out_buf) >= 1280:
            frame, out_buf = out_buf[:1280], out_buf[1280:]
            s = float(list(model.predict(frame).values())[0])
            block += 1
            above = above + 1 if s > THRESHOLD else 0
            if above >= 2 and time.time() - last_hit > 3:
                above = 0
                last_hit = time.time()
                print("*** ALEXA (score %.2f) ***" % s, flush=True)
                wake()
