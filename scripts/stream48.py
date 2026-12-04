#!/usr/bin/env python3
"""Stream the mic array's first channel at its native 48 kHz to the wake-word host.

The ADC hands out audio at half speed (a 1 kHz tone arrives at 500 Hz), which the host
corrects by decimating by two and resampling to 16 kHz.
"""
import array
import socket
import subprocess
import sys

HOST = sys.argv[1] if len(sys.argv) > 1 else "192.168.88.238"
PORT = int(sys.argv[2]) if len(sys.argv) > 2 else 9999
CH = 4
RATE = 48000
BLOCK = RATE // 50          # 20 ms

p = subprocess.Popen(["arecord", "-D", "hw:0,8", "-f", "S16_LE", "-c", str(CH),
                      "-r", str(RATE), "-t", "raw"],
                     stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0)

sock = socket.create_connection((HOST, PORT))
print("streaming 48k ch0 to %s:%d" % (HOST, PORT), flush=True)

while True:
    data = p.stdout.read(BLOCK * CH * 2)
    if not data:
        break
    a = array.array("h")
    a.frombytes(data)
    sock.sendall(a[0::CH].tobytes())
