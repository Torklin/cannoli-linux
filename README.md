# cannoli-linux

Running **Alpine Linux** on an **Amazon Echo Dot 5 (cannoli, MediaTek MT8519BAAV)** with the
**stock, signed Amazon kernel** (`5.4.86-ab0013323246848`). No kernel replacement, no unlocked
bootloader: the ramdisk boots the original boot image and switches root to a squashfs on slot B.

## Status

| Feature | State |
|---|---|
| Boot (slot B, stock signed kernel) | works |
| Speaker output (TAS2764 over AFE/DPCM) | works |
| Microphone array (TLV320ADC5140, 4 ch / 48 kHz, ch1–3 live) | works |
| Tap gestures (acoustic, 1/2/3 taps) | works |
| Wake word "Alexa" (openWakeWord on a host) | works — the capture runs at half speed, the host corrects it |
| Bluetooth A2DP **sink**: SBC, AAC, aptX, aptX HD | works |
| Bluetooth bonds surviving reboot | works (stored on the `userdata` UBIFS volume) |
| SSH (dropbear, key-only) | works |
| Temperature (5 NTC thermistors via hwmon) | works, calibration pending |
| LED ring | owned by the SCP co-processor, Linux writes are repainted — takeover in progress |
| Ambient light (`tsl2540`) | device tree present, not wired up yet |
| HFP calls | the HF profile registers, no SCO link yet |
| LDAC sink | **not working** — negotiated, but no frames reach the codec |
| Ultrasonic presence / tap-to-snooze | not started (needs reverse engineering of CPLD/NNA) |

## Where to start

[`docs/handoff.md`](docs/handoff.md) is the entry point: what works, the open work in priority
order, the infrastructure paths and the flashing rules learned the hard way.

## Layout

```
docs/     findings and procedures
scripts/  files that live on the device (init scripts, ALSA config, helpers)
server/   host-side wake-word server
tools/    kernel/module build helpers and the SCP disassembly wrapper
```

[`docs/rootfs.md`](docs/rootfs.md) is the canonical map of what lands where on the device.

Documentation index:

| doc | what it covers |
|---|---|
| [`docs/handoff.md`](docs/handoff.md) | current state, open work, infrastructure, flashing rules |
| [`docs/rootfs.md`](docs/rootfs.md) | the image: base, packages, every file this project adds |
| [`docs/flashing.md`](docs/flashing.md) | slot B, preloader/fastboot, squashfs requirements |
| [`docs/release.md`](docs/release.md) | publishing the image as a release asset |
| [`docs/audio.md`](docs/audio.md) | why the speaker needs the `O04 I40 Switch` and a 48 kHz plug |
| [`docs/bluetooth.md`](docs/bluetooth.md) | BT core as modules, `stpbt` -> `vhci` bridge, BlueZ/bluealsa, bonds |
| [`docs/bt-modules.md`](docs/bt-modules.md) | building the BT core against the stock signed kernel (CRC matching) |
| [`docs/ldac.md`](docs/ldac.md) | how far LDAC gets and why no PCM arrives |
| [`docs/led.md`](docs/led.md) | the ring belongs to the SCP; the `aceLedMgr` reverse engineering |
| [`docs/sensors.md`](docs/sensors.md) | temperature sensors, ambient light, microphones, CPLD/NNA notes |
| [`docs/tap.md`](docs/tap.md) | acoustic tap detection without an accelerometer |
| [`docs/wakeword.md`](docs/wakeword.md) | openWakeWord on a host, and the half-speed capture fix |
| [`docs/network.md`](docs/network.md) | Wi-Fi bring-up (vendor `wlan_mt7663_sdio`), `wpa_supplicant`, DHCP |
| [`docs/ssh.md`](docs/ssh.md) | dropbear, key-only access |

## Related projects

* [TECHO5](https://github.com/Gamer92000/cannoli-os-builder) — the toolchain used to build the
  rootfs image, cross-compile kernel modules and flash slot B. This repository only contains the
  Linux-side work (configuration, drivers setup, notes) and expects that toolchain for flashing.

## Hardware notes

* SoC: MediaTek MT8519BAAV, 4x Cortex-A55, armv7 userspace (the stock kernel is 32-bit).
* Audio: MT8519 AFE (DPCM) -> TAS2764 amplifier.
* Mics: TLV320ADC5140 4-channel ADC -> ETDM1_IN -> AFE UL8; channels 1–3 are wired.
* BT: MT7663 combo, exposed through the vendor `btmtksdio.ko` as `/dev/stpbt` (raw H4).
* The stock kernel has `CONFIG_BT` disabled, so the BT core is loaded as modules built against
  the very same kernel with CRC versioning checks.
* Ring: 12 RGB LEDs behind an LP5036, driven by the SCP co-processor over its own I²C bus.
* Root filesystem is a read-only squashfs; writable state lives in tmpfs (`/var`) or on the
  `userdata` UBI volume.

## License

MIT for the contents of this repository. Kernel modules, firmware and Amazon boot images are
**not** part of it.
