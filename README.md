# cannoli-linux

Running **Alpine Linux** on an **Amazon Echo Dot 5 (cannoli, MediaTek MT8519BAAV)** with the
**stock, signed Amazon kernel** (`5.4.86-ab0013323246848`). No kernel replacement, no unlocked
bootloader: the ramdisk boots the original boot image and switches root to a squashfs on slot B.

## Status

| Feature | State |
|---|---|
| Boot (slot B, stock signed kernel) | works |
| Speaker output (TAS2764 over AFE/DPCM) | works |
| Bluetooth A2DP **sink**: SBC, AAC, aptX, aptX HD | works |
| Bluetooth bonds surviving reboot | works (stored on the `userdata` UBIFS volume) |
| SSH (dropbear, key-only) | works |
| Temperature (5 NTC thermistors via hwmon) | works, calibration pending |
| Ambient light (`tsl2540`) | device tree present, not wired up yet |
| LDAC sink | **not working** (see `docs/bluetooth.md`) |
| Ultrasonic presence / tap-to-snooze | not started (needs reverse engineering of CPLD/NNA) |

## Layout

```
docs/     findings and procedures
scripts/  files that live on the device (init scripts, ALSA config, helpers)
```

Documentation index:

* `docs/audio.md` — why the speaker needs the `O04 I40 Switch` and a 48 kHz plug.
* `docs/bluetooth.md` — BT core as modules, `stpbt` -> `vhci` bridge, BlueZ/bluealsa, codecs,
  bonds on `userdata`, and the LDAC negative result.
* `docs/bt-modules.md` — how the BT core is built against the stock signed kernel so that every
  symbol CRC matches (the long part); runnable builders live in `tools/`.
* `docs/sensors.md` — which temperature sensors actually exist, ambient light, CPLD/NNA notes.
* `docs/network.md` — Wi-Fi bring-up (vendor `wlan_mt7663_sdio`), `wpa_supplicant`, DHCP.
* `docs/flashing.md` — slot B, preloader/fastboot, squashfs requirements.
* `docs/ssh.md` — dropbear, key-only access.
* `docs/uboot-bypass.md` — research: disabling the FIT signature checks in U-Boot so a
  self-built kernel can boot (`tools/uboot-noverify.py`). **Not used by this project** —
  kept for the case a feature needs a kernel change instead of modules.

## Related projects

* [TECHO5](https://github.com/Gamer92000/cannoli-os-builder) — the toolchain used to build the
  rootfs image, cross-compile kernel modules and flash slot B. This repository only contains the
  Linux-side work (configuration, drivers setup, notes) and expects that toolchain for flashing.

## Hardware notes

* SoC: MediaTek MT8519BAAV, 4x Cortex-A55, armv7 userspace (the stock kernel is 32-bit).
* Audio: MT8519 AFE (DPCM) -> TAS2764 amplifier.
* BT: MT7663 combo, exposed through the vendor `btmtksdio.ko` as `/dev/stpbt` (raw H4).
* The stock kernel has `CONFIG_BT` disabled, so the BT core is loaded as modules built against
  the very same kernel with CRC versioning checks.
* Root filesystem is a read-only squashfs; writable state lives in tmpfs (`/var`) or on the
  `userdata` UBI volume.

## License

MIT for the contents of this repository. Kernel modules, firmware and Amazon boot images are
**not** part of it.
