#!/usr/bin/env python3
"""Wake word server: corrected mic stream -> openWakeWord "alexa" -> "WAKE" back to the board.

Two things matter here, both learned the hard way on the unit:

* reading and scoring are decoupled. Inference takes tens of milliseconds per frame, and a
  socket read at that pace makes the board's writes back up and time out, which costs audio.
  A reader thread drains the socket into a queue and the scoring loop takes what is there.
* connections are accepted in a loop. The board reconnects after every reboot, and a server
  that accepts once leaves the new connection in the backlog with nobody reading it - which
  looks exactly like "it ignores me".
"""
import os
import queue
import socket
import sys
import threading
import time

import numpy as np
from scipy.signal import resample_poly
import openwakeword
from openwakeword.model import Model

PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 9999
THRESHOLD = float(os.environ.get("WW_THRESHOLD", "0.5"))
BLOCK = 3840

base = os.path.join(os.path.dirname(openwakeword.__file__), "resources", "models")
model = Model(wakeword_model_paths=[os.path.join(base, "alexa_v0.1.onnx")])
print("alexa loaded, port %d, threshold %.2f" % (PORT, THRESHOLD), flush=True)

srv = socket.socket()
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("0.0.0.0", PORT))
srv.listen(4)


def reader(conn, chunks):
    while True:
        try:
            data = conn.recv(16384)
        except OSError:
            break
        if not data:
            break
        try:
            chunks.put_nowait(data)
        except queue.Full:
            # keep up with real time: stale audio is worse than none
            try:
                chunks.get_nowait()
            except queue.Empty:
                pass
            try:
                chunks.put_nowait(data)
            except queue.Full:
                pass
    chunks.put(None)


def score(conn, chunks):
    raw_buf = np.zeros(0, dtype=np.float32)
    out_buf = np.zeros(0, dtype=np.int16)
    above = 0
    last_hit = 0.0
    while True:
        data = chunks.get()
        if data is None:
            return
        chunk = np.frombuffer(data, dtype="<i2").astype(np.float32)
        raw_buf = np.concatenate((raw_buf, chunk))
        while len(raw_buf) >= BLOCK:
            seg, raw_buf = raw_buf[:BLOCK], raw_buf[BLOCK:]
            # the capture runs fast; the documented correction is decimate by two, then
            # 48k -> 16k
            y = resample_poly(seg[::2], 1, 3)
            out_buf = np.concatenate((out_buf, np.clip(y, -32768, 32767).astype(np.int16)))
            while len(out_buf) >= 1280:
                frame, out_buf = out_buf[:1280], out_buf[1280:]
                s = float(list(model.predict(frame).values())[0])
                above = above + 1 if s > THRESHOLD else 0
                if above >= 2 and time.time() - last_hit > 3:
                    above = 0
                    last_hit = time.time()
                    print("*** ALEXA (score %.2f) ***" % s, flush=True)
                    try:
                        conn.sendall(b"WAKE\n")
                    except OSError:
                        return


while True:
    conn, addr = srv.accept()
    print("connected from", addr, flush=True)
    chunks = queue.Queue(maxsize=64)
    threading.Thread(target=reader, args=(conn, chunks), daemon=True).start()
    try:
        score(conn, chunks)
    except Exception as e:
        print("session ended: %s" % e, flush=True)
    try:
        conn.close()
    except OSError:
        pass
    print("disconnected", flush=True)
