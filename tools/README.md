# tools

These three files come from [TECHO5](https://github.com/Gamer92000/cannoli-os-builder)
(`tools/linux/`), MIT licensed, © 2026 TECHO5 contributors — included here so that the module
build described in `docs/bt-modules.md` is actually reproducible instead of "somewhere on a
laptop". Only copyright/attribution added; the code is unchanged.

| file | what it does |
|---|---|
| `cannoli-kernel.sh` | kernel tree + config + build + CRC/vermagic checks (sourced by the script below) |
| `build-cannoli-bt-modules.sh` | builds `bluetooth.ko`, `hci_vhci.ko`, `rfcomm.ko`, `ecdh_generic.ko`, `ecc.ko` and verifies them |
| `kcrc.py` | reads the shipped kernel's symbol CRCs and config out of the stock `boot.img` |

Usage (details in `docs/bt-modules.md`):

```
FILL=<6.5.5.5 drop>/kernel/mediatek/5.4 \
BOOTIMG=<stock boot.img> \
STOCK_MODULES=(<stock module>.ko) \
tools/build-cannoli-bt-modules.sh <6.5.7.1 drop>/platform.tar <stock boot.img> <stock>.ko
```

It needs a Linux environment (WSL is fine), the musl.cc `armv7l-linux-musleabihf-` cross compiler
(`CROSS_COMPILE`), and Amazon's source drops; it does not need root.
