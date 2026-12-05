#!/usr/bin/env python3
"""Disassemble a flat RISC-V image with llvm-mc, keeping addresses.

The firmware is linked at base 0, so the file offset is the address.
"""
import subprocess
import sys

src, out = sys.argv[1], sys.argv[2]
data = open(src, "rb").read()

offsets = []
i = 0
while i + 1 < len(data):
    offsets.append(i)
    half = data[i] | (data[i + 1] << 8)
    i += 4 if (half & 3) == 3 else 2

lines = []
for off in offsets:
    n = 4 if (data[off] | (data[off + 1] << 8)) & 3 == 3 else 2
    chunk = data[off:off + n]
    lines.append(" ".join("0x%02x" % b for b in chunk))

proc = subprocess.run(["llvm-mc", "-disassemble", "-triple=riscv32", "-mattr=+c"],
                      input="\n".join(lines).encode(), capture_output=True)
text = proc.stdout.decode("utf-8", "replace").splitlines()

with open(out, "w") as fh:
    for off, ins in zip(offsets, text):
        fh.write("%08x  %s\n" % (off, ins.strip()))
print("instructions: %d, output lines: %d, stderr: %d bytes"
      % (len(offsets), len(text), len(proc.stderr)))
