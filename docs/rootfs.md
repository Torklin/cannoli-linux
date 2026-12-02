# The root filesystem

The image is an Alpine Linux 3.24.4 `armhf` minirootfs plus the files below. It is mounted read-only
from slot B; everything writable lives in tmpfs or on the `userdata` UBI volume.

## Base

* Alpine **3.24.4** minirootfs, `armhf` (the stock kernel is 32-bit, so the whole userland is armv7).
* Base world: `alpine-baselayout alpine-keys alpine-release apk-tools busybox musl-utils python3`
  and a few `py3-*` modules.

## Packages added

Installed by extracting the `.apk` archives (the build host is Arch, not Alpine):

| package | why |
|---|---|
| `bluez` | `bluetoothd` 5.86, `bluetoothctl`, `hciconfig` |
| `bluez-alsa` | `bluealsa` — A2DP sink and the ALSA PCM plugin |
| `bluez-deprecated` | `hciconfig`/`hcitool` |
| `dbus` | system bus for BlueZ (socket in `/tmp`) |
| `dropbear` + `utmps-libs` + `skalibs-libs` | SSH |

Dependencies come along automatically (`dbus-libs`, `libexpat`, `libffi`, `libfreeaptx`, `libldac`,
`libsbc`, `spandsp`, `mpg123-libs`, `opus`, `liblc3`, `tiff`, `libwebp`, `zlib`, `zstd`, `pcre2`,
`ncurses-libs`, `readline`, …).

Caveat: because the packages were extracted rather than `apk add`ed, `/etc/apk/world` only lists the
minirootfs base. A rebuild from a real Alpine host should use `apk add bluez bluez-alsa dbus dropbear`
instead, so that the package database stays consistent.

## Files this project adds

| path | purpose |
|---|---|
| `/etc/mt76-start.sh` | Wi-Fi (vendor `wlan_mt7663_sdio`) + the AFE `O04 I40` switch + speaker volume (−12 dB) |
| `/etc/bt-start.sh` | the whole Bluetooth stack (see `docs/bluetooth.md`) |
| `/etc/ssh-start.sh` | dropbear (see `docs/ssh.md`) |
| `/etc/asound.conf` | `pcm.speaker` — 48 kHz plug in front of `hw:0,1` |
| `/etc/dbus-bt.conf` | minimal system bus config, socket `unix:path=/tmp/dbus/system_bus_socket` |
| `/etc/wpa_supplicant.conf` | Wi-Fi networks (see `docs/network.md`) |
| `/etc/bluetooth/main.conf` | BlueZ config from the package |
| `/usr/local/bin/btbridge` | `/dev/stpbt` ⇄ `/dev/vhci` bridge (from TECHO5) |
| `/usr/local/bin/btplay.sh` | `arecord` from bluealsa → `aplay -D speaker` |
| `/lib/modules/techo5/bt/*.ko` | `bluetooth`, `hci_vhci`, `rfcomm`, `ecdh_generic`, `ecc` (see `docs/bt-modules.md`) |
| `/usr/var/lib/bluealsa` | writable-ish path bluealsa wants for its storage (on the read-only root it just silences the warnings) |
| `/root/.ssh/authorized_keys` | the one key allowed to log in |

`inittab` gains three lines; they are backgrounded because each takes seconds and the getty must not
wait:

```
::sysinit:/bin/sh -c '/etc/mt76-start.sh >/dev/null 2>&1 &'
::sysinit:/bin/sh -c '/etc/ssh-start.sh >/dev/null 2>&1 &'
::sysinit:/bin/sh -c '/etc/bt-start.sh >/dev/null 2>&1 &'
```

## Writable state

* `/var` — tmpfs (bluealsa run dir, bluealsa lib dir, tmp dirs).
* `/var/lib/bluetooth` — mounted from `/dev/ubi0_12` (the `userdata` UBIFS volume, ~124 MB free), so
  BlueZ bonds and the `trusted` flag survive reboots.
* `/tmp` — tmpfs, holds the D-Bus socket, logs and the dropbear host keys.

## Building

```sh
mksquashfs rootfs rootfs.squashfs -comp gzip -b 131072 -all-root -noappend -no-xattrs
```

`-no-xattrs` is mandatory — the stock kernel refuses a squashfs with xattrs. The result is ~87 MiB and
is flashed to `system_b` (see `docs/flashing.md`).

## Not in this repository

* the BT kernel modules themselves — built by `tools/` (`docs/bt-modules.md`);
* `btbridge` — TECHO5's binary;
* Amazon's `boot.img`/kernel and any FireOS pieces.
