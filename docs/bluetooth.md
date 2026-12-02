# Bluetooth: A2DP sink with BlueZ 5.86 + bluealsa

## Why modules

The stock Amazon kernel is built with `CONFIG_BT` disabled, but it *does* ship the MediaTek
`btmtksdio.ko` vendor driver that exposes the MT7663 controller as `/dev/stpbt` (raw H4).
The BT core and HCI drivers are therefore built as modules against that exact kernel:

```
ecc.ko  ecdh_generic.ko  bluetooth.ko  hci_vhci.ko  rfcomm.ko
```

They are cross-compiled with `MODVERSIONS` support and every symbol CRC is checked against the
shipped kernel before the modules are accepted (`vermagic 5.4.86-ab0013323246848`). Loading a
module with a wrong CRC fails with "disagrees about version of symbol".

Load order: `btmtksdio` (vendor) first, then `ecc`, `ecdh_generic`, `bluetooth`, `hci_vhci`,
`rfcomm`.

## Bridging /dev/stpbt to an HCI device

`/dev/stpbt` speaks raw H4, which is what the kernel's `hci_vhci` expects, so a small userspace
bridge copies bytes between `/dev/stpbt` and `/dev/vhci`:

```
mt7663 -> btmtksdio.ko -> /dev/stpbt  <->  btbridge  <->  /dev/vhci  <-> hci_vhci.ko -> hci0
```

`btbridge` is part of the TECHO5 project (`github.com/Gamer92000/cannoli-os-builder`), not of this
repository. It sets the controller address (from the device's `idme`/`persist`) before the HCI
device is registered.

Gotchas:

* `/dev/vhci` is created by `hci_vhci` when the module is loaded; if it disappears, `mknod /dev/vhci c 10 137`.
* `hci_vhci` cannot be unloaded. Killing `btbridge` removes `hci0`, but the next bridge instance
  registers a **new index** (`hci1`) if the old one was not torn down cleanly. Two adapters with
  the same BD address make `bluetoothd` fail with `l2cap_bind: Address in use (98)` and
  "Unable to register new adapter".
* Consequence: start **one** `btbridge`, and if you must restart it, restart everything below it.

## Userspace stack

* `dbus` — a small system bus on a socket in `/tmp` (`/etc/dbus-bt.conf`), because the rootfs is
  read-only and `/run` does not exist.
* `bluez` 5.86 (`bluetoothd -n -f /etc/bluetooth/main.conf`).
* `bluez-alsa` 4.3.1 (`bluealsa -p a2dp-sink -c sbc -c aac -c aptx -c aptx-hd`).
  Codec flags are repeatable single values, not a comma-separated list.

`DBUS_SYSTEM_BUS_ADDRESS=unix:path=/tmp/dbus/system_bus_socket` must be exported for
`bluetoothd`, `bluealsa` and `bluetoothctl`; without it `bluetoothd` exits with
"D-Bus setup failed".

## Pairing pitfalls

* `bluetoothctl --agent` is **interactive**: with `NoInputNoOutput` it still asks
  "Authorize service … (yes/no)" on stdin. With a non-tty stdin it answers
  `org.bluez.Error.Canceled`, which shows up as `a2dp.c:auth_cb() Access denied` and the phone
  drops the connection right after the A2DP channel is opened.
* The reliable way is to **trust** the device:

  ```sh
  bluetoothctl trust AA:BB:CC:DD:EE:FF
  ```

  A trusted device skips service authorization entirely.
* Bonds are stored in `/var/lib/bluetooth`. On a read-only rootfs that is tmpfs and lost on
  reboot, so `/var/lib/bluetooth` is mounted from the writable `userdata` UBI volume
  (`/dev/ubi0_12`, UBIFS). Bonds and the trust flag then survive reboots.

## Auto-connect / playback

`scripts/btplay.sh` loops `arecord -D bluealsa:DEV=<phone>,PROFILE=a2dp | aplay -D speaker`.
A2DP has no "start" event worth hooking here, so the loop simply retries; when the phone starts
streaming, the bluealsa PCM appears and the pipeline connects.

## LDAC — negative result

Goal: LDAC **sink** (phone -> speaker).

1. Alpine's `libldac` 2.0.2.3 provides only `libldacBT_enc.so.2` and `libldacBT_abr.so.2`
   (`so:` entries confirm it). No decoder.
2. bluez-alsa's `--enable-ldac` needs pkg-config `ldacBT-dec >= 2.0.0` for
   `HAVE_LDAC_DECODE`. Without it, LDAC exists only as a **source** (encoder).
3. Two decoders were tried:
   * reverse-engineered `libldacdec` (anonymix007) — builds, bluealsa registers
     `A2DP/LDAC/sink/1,2`, but on an actual stream no PCM is produced;
   * Sony's own decoder sources released for open-vela
     (`github.com/open-vela/external_libldac`) — cross-compiles cleanly
     (`make -f libldacBT.mk ENCODE_ONLY= DECODE_ONLY=TRUE`), bluealsa starts, the transport is
     created (`State: active`, `Codec: 255`) and the bluealsa PCM opens, but `arecord` returns
     **0 bytes** at 48, 88.2 and 96 kHz.
4. PipeWire 1.6 added an LDAC decoder upstream, and Alpine ships `pipewire-spa-bluez` 1.6.8 with
   `libspa-codec-bluez5-ldac.so`, but that plugin links only `libldacBT_enc`/`libldacBT_abr` —
   the decode path is compiled out because Alpine has no `ldacbt-dec` package.

So on Alpine's packages LDAC cannot be a sink. The working maximum is **aptX HD**
(24 bit / 48 kHz). LDAC would require building PipeWire from source against a working
`ldacBT-dec`, which is why the codec is deliberately **not** advertised in `bt-start.sh`: if it
is, phones negotiate LDAC and then hang (the player clock crawls because nobody drains the
stream).
