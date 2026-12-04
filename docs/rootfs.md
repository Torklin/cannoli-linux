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
| `/etc/mic-start.sh` | binds the ADC and applies the capture mixer path (see `docs/sensors.md`) |
| `/etc/tap-start.sh` | waits for the ADC to be bound, then execs `tapd.py` |
| `/usr/local/bin/btbridge` | `/dev/stpbt` ⇄ `/dev/vhci` bridge (from TECHO5) |
| `/usr/local/bin/btplay.sh` | `arecord` from bluealsa → `aplay -D speaker` |
| `/usr/local/bin/micrec.sh` | `arecord -D hw:0,8`, 4 channels / 48 kHz |
| `/usr/local/bin/tapd.py` | acoustic tap detector (see `docs/tap.md`) |
| `/usr/local/bin/stream48.py` | streams channel 0 at 48 kHz to the wake-word host |
| `/usr/local/bin/wake.sh` | wake feedback: ring blue, chime, fade out (see `docs/wakeword.md`) |
| `/usr/local/bin/tempmon.sh` | temperature logger / threshold action (see `docs/sensors.md`) |
| `/usr/local/bin/wifi-watchdog.sh` | keeps `wlan0` associated and addressed (see `docs/network.md`) |
| `/lib/modules/techo5/bt/*.ko` | `bluetooth`, `hci_vhci`, `rfcomm`, `ecdh_generic`, `ecc` (see `docs/bt-modules.md`) |
| `/lib/modules/techo5/cannoli_hwfixup.ko` | releases the ADC reset regulator, brings up amp and ring (from TECHO5) |
| `/usr/var/lib/bluealsa` | writable-ish path bluealsa wants for its storage (on the read-only root it just silences the warnings) |
| `/root/.ssh/authorized_keys` | the one key allowed to log in |

`inittab` starts six bring-up scripts before `rcS`; they are backgrounded because each takes
seconds and the getty must not wait:

```
::sysinit:/bin/sh -c '/etc/mt76-start.sh >/dev/null 2>&1 &'
::sysinit:/bin/sh -c '/etc/mic-start.sh >/dev/null 2>&1 &'
::sysinit:/bin/sh -c '/etc/tap-start.sh >>/tmp/tapd.log 2>&1 &'
::sysinit:/bin/sh -c '/etc/ssh-start.sh >/dev/null 2>&1 &'
::sysinit:/bin/sh -c '/etc/bt-start.sh >/dev/null 2>&1 &'
::sysinit:/bin/sh -c '/usr/local/bin/wifi-watchdog.sh >/dev/null 2>&1 &'
```

`tap-start.sh` waits up to 30 s for `4-004c` to appear, so its position relative to `mic-start.sh`
does not matter; the detector logs to `/tmp/tapd.log`.

`scripts/` is the source for the files above: a change there needs a rebuild and a reflash. On the
currently flashed image `stream48.py`, `wake.sh` and `tempmon.sh` are not present yet — they are the
newest additions — and the copies of `asound.conf`, `bt-start.sh`, `btplay.sh`, `dbus-bt.conf` and
`ssh-start.sh` predate the cleanup of those scripts.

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
