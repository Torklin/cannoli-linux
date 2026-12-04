#!/bin/bash
# Disassemble a byte range of the SCP firmware with llvm-mc (handles RVC).
START=${1:-0x1c700}
COUNT=${2:-1024}
python3 - "$START" "$COUNT" <<'EOF' > /tmp/range.hex
import sys
start = int(sys.argv[1], 0)
count = int(sys.argv[2], 0)
data = open('/home/krivoboba/scp-fw.bin', 'rb').read()[start:start + count]
print(" ".join("0x%02x" % b for b in data))
EOF
llvm-mc -disassemble -triple=riscv32 -mattr=+c < /tmp/range.hex 2>&1 | head -60
