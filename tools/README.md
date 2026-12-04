# tools

`cannoli-kernel.sh`, `build-cannoli-bt-modules.sh` and `kcrc.py` come from
[TECHO5](https://github.com/Gamer92000/cannoli-os-builder) (`tools/linux/`), MIT licensed,
© 2026 TECHO5 contributors — included here so that the module build described in
`docs/bt-modules.md` is actually reproducible instead of "somewhere on a laptop". Only
copyright/attribution added; the code is unchanged.

`scp-dis.sh` is written here: the SCP co-processor firmware (see `docs/led.md`) needs a RISC-V
disassembler that handles compressed instructions, which is why it wraps `llvm-mc`.

| file | what it does |
|---|---|
| `cannoli-kernel.sh` | kernel tree + config + build + CRC/vermagic checks (sourced by the script below) |
| `build-cannoli-bt-modules.sh` | builds `bluetooth.ko`, `hci_vhci.ko`, `rfcomm.ko`, `ecdh_generic.ko`, `ecc.ko` and verifies them |
| `kcrc.py` | reads the shipped kernel's symbol CRCs and config out of the stock `boot.img` |
| `scp-dis.sh` | disassembles a byte range of the SCP image (`llvm-mc -triple=riscv32 -mattr=+c`) |

Usage (details in `docs/bt-modules.md`):

```
FILL=<6.5.5.5 drop>/kernel/mediatek/5.4 \
BOOTIMG=<stock boot.img> \
STOCK_MODULES=(<stock module>.ko) \
tools/build-cannoli-bt-modules.sh <6.5.7.1 drop>/platform.tar <stock boot.img> <stock>.ko
```

The build scripts need a Linux environment (WSL is fine), the musl.cc
`armv7l-linux-musleabihf-` cross compiler (`CROSS_COMPILE`), and Amazon's source drops; they do not
need root.

`scp-dis.sh` needs `python3` and `llvm-mc` (any LLVM that knows `riscv32 -mattr=+c`) and the SCP
image dumped from `/dev/ubi0_16`; it prints a byte range, so the arguments are a start offset and a
length.
