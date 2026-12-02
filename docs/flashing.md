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
   drops the device into **fastboot** on slot B.
2. Power on; the device enumerates as an Android fastboot device.
3. Flash and reboot:

```
fastboot flash system_b rootfs.squashfs
fastboot reboot
```

Only `system_b` is written; `uboot_*`, `boot_*`, `persist`, `idme` are left alone.

## Verification after boot

* serial console appears as `/dev/ttyACM0` (Alpine getty), or SSH answers on the network
* `uname -r` -> `5.4.86-ab0013323246848`
* `arecord -l` / `aplay -l` show the MT8519 card with the TAS2764 and the ADC
* `/sys/class/bluetooth/hci0` exists
* `aplay -D speaker` works (see `docs/audio.md` for the AFE switch)

## Getting the device back to stock

Reflash the original Amazon images for `boot_b` and `system_b` from the preloader/fastboot combo;
nothing outside slot B is modified by this project.
