#!/usr/bin/env python3
"""Wrap a flat RISC-V blob into a minimal ELF32 so llvm-objdump can disassemble it.

usage: mkVelf.py <blob> <out.elf>
"""
import struct
import sys

blob = open(sys.argv[1], "rb").read()
out = sys.argv[2]

EHDR = 52
PHDR = 32
BASE = EHDR + PHDR
size = len(blob)

e_ident = b"\x7fELF" + bytes([1, 1, 1, 0]) + b"\x00" * 8     # 32-bit, little, v1
hdr = e_ident
hdr += struct.pack("<HHIIIIIHHHHHH",
                   2,          # ET_EXEC
                   243,        # EM_RISCV
                   1,          # version
                   0,          # entry
                   EHDR,       # phoff
                   0,          # shoff
                   0x0001,     # flags: RVC
                   EHDR,       # ehsize
                   PHDR,       # phentsize
                   1,          # phnum
                   40,         # shentsize
                   0, 0)       # shnum, shstrndx

phdr = struct.pack("<IIIIIIII",
                   1,          # PT_LOAD
                   BASE,       # offset: the blob starts after the headers
                   0,          # vaddr
                   0,          # paddr
                   size,       # filesz
                   size,       # memsz
                   5,          # R+X
                   4)          # align

with open(out, "wb") as fh:
    fh.write(hdr + phdr + blob)
print("wrote %s (%d bytes of code)" % (out, size))
