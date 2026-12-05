#!/usr/bin/env python3
"""Resolve auipc/lui + addi address materialisations in a RISC-V disassembly.

usage: find_xref.py <disassembly> [lo] [hi]
Prints every resolved value inside [lo, hi) with the site that builds it.
"""
import re
import sys

path = sys.argv[1]
lo = int(sys.argv[2], 16) if len(sys.argv) > 2 else 0x20000
hi = int(sys.argv[3], 16) if len(sys.argv) > 3 else 0x30000

ins = []
for raw in open(path, errors="replace"):
    m = re.match(r"\s*([0-9a-f]+):\s+([0-9a-f ]+?)\s{2,}(\S+)(.*)", raw)
    if not m:
        continue
    ins.append((int(m.group(1), 16), m.group(3), m.group(4).strip()))

print("parsed %d instructions" % len(ins))

found = {}
for idx, (addr, mnem, ops) in enumerate(ins):
    if mnem not in ("auipc", "lui"):
        continue
    m1 = re.match(r"(\w+),\s*0x([0-9a-f]+)", ops)
    if not m1:
        continue
    reg, hi20 = m1.group(1), int(m1.group(2), 16)
    for j in range(idx + 1, min(idx + 4, len(ins))):
        a2, m2, o2 = ins[j]
        if m2 != "addi":
            continue
        m3 = re.match(r"(\w+),\s*(\w+),\s*(0x[0-9a-f]+|-?\d+)", o2)
        if not m3 or m3.group(1) != reg or m3.group(2) != reg:
            continue
        val = (int(m3.group(3), 0))
        value = ((addr if mnem == "auipc" else 0) + (hi20 << 12) + val) & 0xFFFFFFFF
        if lo <= value < hi:
            found.setdefault(value, []).append(addr)
        break

for value in sorted(found):
    sites = ", ".join("0x%x" % s for s in found[value][:4])
    print("0x%06x <- %s" % (value, sites))
