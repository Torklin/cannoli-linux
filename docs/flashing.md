# Flashing slot B

The boot chain stays untouched: the original `uboot_a`/`uboot_b` and `boot_a`/`boot_b` images are
kept, and slot B only carries the Linux root filesystem.

## Image

```
mksquashfs rootfs rootfs.squashfs -comp gzip -b 131072 -all-root -noappend -no-xattrs
```

`-no-xattrs` is mandatory: the stock kernel cannot mount a squashfs that stores xattrs, and the
device silently falls back to the Android ramdisk shell instead of Linux.

## Writing it

1. Power the device off and start a preloader listener on the host (the MediaTek preloader shows
   up as a USB serial device for a short window). The listener answers the preloader handshake and
   drops the device into **fastboot on slot B**.
2. Power on; the device enumerates as an Android fastboot device.
3. Flash and reboot:

```
fastboot -S 4M flash system_b rootfs.squashfs
fastboot reboot
```

Only `system_b` is written; `uboot_*`, `boot_*`, `persist`, `idme` are left alone.

## Pitfalls found the hard way

* **`set_active b` does not switch slots on this unit.** It answers `OKAY` and `current-slot` stays
  `_a`. Slot B is reached with the `select-b` payload, then a plain `fastboot reboot`. That
  selection lasts until the next power cycle.
* **Slot A cannot boot Linux.** Its FIT config is `cannoli-pvt-aluminum`, which has **no `ramdisk`
  property** — only `cannoli-pvt-aluminum-recovery` (slot B) carries one. A Linux image flashed into
  `boot_a` starts the kernel with no initramfs, prints `Starting kernel ...` and nothing else, and
  the 30 s watchdog resets the unit: a reboot loop. In the UART log the missing line is
  `Loading Ramdisk ... OK`.
* **The watchdog also kills long writes.** A 90 MB `system_b` written as 30 MB chunks can be cut
  off with `Status read failed (No such device)`, leaving a half-written volume. Write it **first**
  and in small pieces (`-S 4M`); uboot/boot images are small and can follow.
* **One fastboot at a time.** A stray `fastboot` process from an earlier attempt holds the USB
  device and the next flash fails with `No such device`. Kill them before starting.
* **A boot loop is a resource, not a dead end:** every cold boot opens the preloader window again
  for about a second, roughly every 30 s. Start the listener before switching the power on, and
  keep the listener in `tmux` so it survives the SSH session.
* **Power script polarity:** in this setup `power.py off` switches the socket *on* and `on` switches
  it *off*. Check the state after every call.

## Getting the device back to stock

The stock images are inside Amazon's OTA (`update-kindle-cannoli-NS6575_user_8349_*.bin`, a zip with
`payload.bin`). `payload_dumper` extracts `boot`, `uboot` and `system` from it:

```
python3 payload_dumper.py --out stock --images boot,uboot,system payload.bin
```

Flash `uboot` into `uboot_a`/`uboot_b`, `boot` into `boot_a`/`boot_b`, `system` into `system_a`,
then `fastboot reboot`. Note the payload header is `magic(4) version(8) manifest_size(8)
signature_size(4) signature manifest`, which matters if the manifest is parsed by hand.

## Verification after boot

* serial console appears as `/dev/ttyACM0` (Alpine getty), or SSH answers on the network
* `uname -r` -> `5.4.86-ab0013323246848`
* `arecord -l` / `aplay -l` show the MT8519 card with the TAS2764 and the ADC
* `/sys/class/bluetooth/hci0` exists
* `aplay -D speaker` works (see `docs/audio.md` for the AFE switch)
