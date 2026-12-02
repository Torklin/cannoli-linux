# Building the Bluetooth kernel modules

This is the part that took the longest, and the part that cannot be skipped: the stock kernel is
signed and has `CONFIG_BT` disabled, so the Bluetooth core has to be built as modules **for that
exact kernel** — and the kernel enforces it.

Everything below is implemented by `tools/build-cannoli-bt-modules.sh` +
`tools/cannoli-kernel.sh` + `tools/kcrc.py` (taken from [TECHO5](https://github.com/Gamer92000/cannoli-os-builder),
MIT; see `tools/README.md`).

## The problem

The kernels Amazon ships are built with `CONFIG_MODVERSIONS`. Every symbol a module imports
carries a 32-bit CRC computed by `genksyms` from the *type* of the symbol, and the kernel refuses
a module whose CRC is not its own:

```
bluetooth: disagrees about version of symbol module_layout
```

So a module built from "roughly the right" source is useless — the CRCs have to match the shipped
kernel byte for byte. `module_layout` alone encodes the layout of `struct module`, and one
different struct member ordering ruins it.

## What is needed

1. **Amazon's kernel source drop** for this device (`Echo_Dot_5th_Gen_src-6.5.7.1-…`, the
   `platform.tar` with `kernel/mediatek/5.4`).
2. **The stock `boot.img`** — it carries two things: the kernel image (from which `kcrc.py`
   extracts the shipped symbol CRCs and the `IKCONFIG` config) and the vermagic.
3. **At least one stock `.ko`** — used to read the exact vermagic string and as a second opinion
   on the CRCs.
4. **The 6.5.5.5 drop** as `FILL` — the newer drop is trimmed to what Amazon's own build
   compiled, so it has no `net/bluetooth` sources at all (BT is off) and no `scripts/config`.
   `cannoli_tree` copies from `FILL` only files the newer drop does not have.
5. A cross compiler — the musl.cc `armv7l-linux-musleabihf-` GCC works.

## The steps that matter

```
FILL=<6.5.5.5 drop>/kernel/mediatek/5.4 \
BOOTIMG=<stock boot.img> \
STOCK_MODULES=(<stock>.ko …) \
tools/build-cannoli-bt-modules.sh <6.5.7.1 drop>/platform.tar <stock boot.img> <stock>.ko …
```

* **Tree**: unpack the drop, fill the gaps from `FILL`; then build the *whole* tree
  (`vmlinux modules`) — `Module.symvers` with the CRCs only exists after vmlinux's objects are
  compiled.
* **Config**: the shipped kernel's own config, extracted from the `IKCONFIG` blob in the boot
  image (`IKCFG_ST…IKCFG_ED`). `mt8519_defconfig` is **not** it (no ext4, no binderfs, …).
  On top of it: `CONFIG_BT=m`, `BT_BREDR`, `BT_LE`, `BT_RFCOMM`, `BT_RFCOMM_TTY`, `BT_HCIVHCI`,
  and off: `BT_HS`, `BT_LEDS`, `BT_HIDP`, `BT_BNEP`, `BT_6LOWPAN`, `BT_DEBUGFS`,
  `BT_HCIBTMTKSDIO` (the vendor `btmtksdio.ko` is used instead).
* **Release string**: `LOCALVERSION=-ab0013323246848`, so the modules' vermagic is
  `5.4.86-ab0013323246848` — exactly the shipped kernel's (it ends with a space, compare byte for
  byte).
* **Soft float**: the kernel is soft-float, while the musl.cc GCC defaults to hard-float. With
  hard float the ARM Makefile's `-march=armv7-a` probe fails ("selected architecture lacks an
  FPU"), the fallback `armv5t` ends up as `.arch` in every `.s`, and the assembler then rejects
  `isb`/`dmb`/`ldrex`. So the build passes `CC="…gcc -mfloat-abi=soft …"`.
* **The GCC 4.9 attribute shim** (`cannoli_gcc49`) — the subtle one. The shipped kernel was built
  with Linaro GCC 4.9.4, and `genksyms` hashes struct *attributes* too. A modern GCC with
  `__has_attribute` marks several structs `__designated_init__` / `__nonstring__`, which GCC 4.9
  never had — so every CRC that reaches such a struct differs even though the layout is identical.
  The script forces the kernel's own GCC-4 attribute table (as a system header, via `-include`).

## Verification (do not skip)

* `cannoli_check_imports` reads `__versions` out of every built `.ko`, looks up each symbol's CRC
  in the shipped kernel (via `kcrc.py`, which parses the boot image and cross-checks against the
  stock modules) and **fails** if a single CRC differs. Result on our build: **267 imports, every
  CRC the shipped kernel's** (16 for the hwfixup modules).
* `cannoli_check_vermagic` compares every `.ko`'s vermagic with the first stock module's, byte for
  byte.

If a check fails, the build stops — a module that merely "loads" but whose CRC differs is the
worst outcome, so nothing is shipped on a warning.

## Load order

The script walks `depends=` (read from `.modinfo`) depth-first and writes `load-order`; on the
device the modules are inserted in that order:

```
ecc.ko  ecdh_generic.ko  bluetooth.ko  hci_vhci.ko  rfcomm.ko
```

`btmtksdio.ko` (Amazon's vendor driver, untouched) is loaded before them.

## What it produced

```
bluetooth.ko      538700
hci_vhci.ko        12916
rfcomm.ko          91496
ecdh_generic.ko     8132
ecc.ko             24112
```

and the modules are stripped of debug info only after the checks.

## Why not just use the 6.5.5.5 tree

Its BT sources are complete, but its *headers* differ from the shipped kernel in a way that shows
up in the CRCs (roughly half of them mismatched). The 6.5.7.1 drop is closer to what was actually
shipped; `FILL` only supplies the missing BT files, never overwriting a file the newer drop has.
That combination is what makes all 267 CRCs line up.
