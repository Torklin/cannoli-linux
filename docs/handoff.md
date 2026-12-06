# Handoff вЂ” state of the port and what comes next

## What this is

Alpine Linux on an **Echo Dot 5 (`cannoli`, MT8519BAAV)** running the **stock signed kernel**
(`5.4.86-ab0013323246848`), slot B. Repo: `github.com/Torklin/cannoli-linux` (private). The
documentation index вЂ” one line per document вЂ” is in `README.md`; `rootfs.md` is the map of what
lands where on the device.

## Working today

* **Sound** вЂ” AFE/DPCM fix, `pcm.speaker` at 48 kHz, mixer `O04 I40 Switch`, speaker volume
  `numid=74` (в€’12 dB = 176).
* **Bluetooth** вЂ” `btbridge` (HCI over `/dev/stpbt` в†’ `/dev/vhci`), `bluealsa` A2DP sink with SBC,
  AAC, aptX, aptX HD; `btplay` loops the captured stream to the speaker.
* **Microphones** вЂ” TLV320ADC5140 (bind `4-004c`), `hw:0,8`, 4 ch 48 kHz, ch1вЂ“3 live.
* **Tap gestures** вЂ” `tapd.py` counts 1/2/3 taps (10 ms windows, peak + rise + HF ratio,
  150 ms refractory, 900 ms series window) and runs an action (mute / HA webhook / command).
* **Wake word "Alexa"** вЂ” openWakeWord `alexa` on a host, fed by `stream48.py`; **the capture runs
  at half speed** (1 kHz tone arrives as 498 Hz), corrected with `x[::2]` then 48kв†’16k. After the
  fix the model scores 0.90вЂ“1.00 and `wake.sh` lights the ring and plays a chime.

## Open work, in priority order

### 1. The LED ring (in progress вЂ” the "correct" route)

The SCP co-processor owns the ring: writes to `/sys/class/leds/lp5036:*` are visible for a fraction
of a second and are then repainted (51 Hz of writes gives a red/blue flicker; unbinding `lp50xx`
does not stop it). See `docs/led.md` for the full evidence and the FireOS animation catalogue.

Where it stands:

* transport `/dev/tinysys_ipc_0..2` (driver `drivers/soc/mediatek/tinysys_ipc.c`);
* AP stack: `libace_ledmgr.so` в†’ `libamf.so` в†’ `libace_aipc.so`;
* SCP firmware (`/dev/ubi0_16`, `images/kernel-1`, 199 104 bytes) is linked at **base 0** and
  disassembles cleanly with **`llvm-mc -disassemble -triple=riscv32 -mattr=+c`** (capstone desyncs
  on RVC); helper: `tools/scp-dis.sh <start> <count>`;
* `aceLedMgr` API offsets are listed in `docs/led.md`; the header codec is `amf_decode_hdr`
  (`0x17984`, accepts a 24- or 23-byte header) and `amf_encode_hdr` (`0x177be`), the fields are
  **big-endian**, and the LED commands are dispatched by `switch (section_code)` at `0xa61c`
  inside `mpcService_getAndProcessSectionData`. The `0x1c700` lead was a dead end: that code is
  `queue.c`, and its constant 6 is a queue depth.

Next step: write a 24-byte big-endian AMF header with protocol `0x08`, the two channel ids and
section code `0x0D`, then walk the 17 candidate codes `0x00..0x10` if the ring does not stop.
`aceLedMgr_stopAllAnimations` is `0xc76c` and exactly one dispatch case calls it (`0xa580`).
Details, the header table and the case-to-handler map are in `docs/led.md`.

Dead ends already checked: running FireOS's own `aipc-probe`/`ledctrl_aipc` under musl or in a
chroot with the extracted bionic linker segfaults (the image has no `ld.config.txt` and no Android
runtime); `libhybris` is for drivers, not executables.

### 2. Wi-Fi stability

The link drops every 20вЂ“30 minutes. Since the 2026-12-04 image this is handled by
`scripts/wifi-watchdog.sh`, started from `inittab`: it re-runs `mt76-start.sh` when `wlan0`
vanishes, restarts `wpa_supplicant` when the association is lost, renews the lease, and keeps power
save off. It proved itself on the first boot after flashing (`no wlan0 - reloading the driver`).
See `docs/network.md`. Still open: a reboot leaves `/var` on tmpfs, and the driver's firmware
handshake takes ~80 s, so the first minute after a cold boot has no network.

### 3. HFP calls — **removed on purpose**

The handsfree path is gone from this port: the four HFP scripts and `docs/hfp-hf-plan.md` were
deleted. The reasons are practical ones. The controller never delivered SCO over HCI (0 bytes in 163
windows), so call audio had to be routed through the AFE's PCM1 by hand; the result was a heavily
distorted caller and an uplink that never reached the phone. Worse, an incoming call left the AFE
rerouted and the amplifier muted, so music stayed silent afterwards until a reboot.

The unit is now **A2DP-only**: `bluealsa -p a2dp-sink` and nothing else, and `scripts/btplay.sh`
carries a stall watchdog that restarts the pipeline when the transport is open but no ACL data
arrives.

Call audio from this speaker is not supported. If it is ever wanted, it has to start from the
driver's audio configuration rather than from mixer surgery.
### 4. LDAC

Documented in `docs/ldac.md`: the phone negotiates LDAC (`Codec: 255`, transport `active`) but no
media packets reach the host вЂ” proven by an instrumented `btbridge` (only 27вЂ“81 byte signalling
packets). Both PipeWire and bluealsa show the same, so the block is below the audio stack (the
controller/firmware). Not solvable in userspace as far as this port has got.

### 5. Web panel + LLM (idea, not started)

A small FastAPI service on the board (or on a server, with a thin agent on the board): device status,
Bluetooth, tap table, ring, Home Assistant connection, LLM endpoint, Wyoming satellite. References:
`Gamer92000/echo-dot-assist` (settings page `:28931`), `aslater3/LibreEcho` (control centre `:8080`),
`HuskerMinion/techo5`, `rhasspy/wyoming-satellite`.

## Infrastructure

* Laptop `192.168.88.238` (user `krivoboba`), HTTP server for pushing files:
  `cd ~/linuximg && python3 -m http.server 8777 --bind 192.168.88.238` в†’ `http://192.168.88.238:8777/bt/`.
* Board `root@192.168.88.120`, key `~/boardkey`; serial console on `/dev/ttyACM0` via
  `~/linuximg/console.py @script` (run it with `sudo`; it holds the port, so kill it before
  preloader work).
* Helpers in `D:\projects\cartridj\tmp\`: `rsh.py` (run on the laptop), `rput.py`, `rget.py`;
  `RSH_PASS` for sudo.
* Power: HA host `ssh -p 8080 krivoboba@77.75.8.24`, `python3 /tmp/power.py off|on` вЂ” **polarity is
  inverted**: `off` powers the unit *on*, `on` powers it *off*.
* Stock images extracted from Amazon's OTA (`update-kindle-cannoli-NS6575_user_8349_*.bin`, a zip
  with `payload.bin`) with `payload_dumper`: `~/ota/stock/{boot,uboot,system}.img`.

## Flashing rules (learned the hard way)

* Only `system_b` is written; never touch `uboot_*`/`boot_*` for routine updates.
* `fastboot set_active b` **does not switch slots** on this unit; slot B is reached with the
  `select-b` payload and then a plain `fastboot reboot`. The unit now boots slot B by default.
* Slot A's FIT config (`cannoli-pvt-aluminum`) has **no ramdisk property** вЂ” a Linux image flashed
  into `boot_a` starts and dies in a 30 s watchdog loop.
* A 90 MB `system_b` must be written **first** and in 4 MiB pieces (`fastboot -S 4M`); the watchdog
  otherwise kills the write (`Status read failed (No such device)`), leaving a half-written volume.
* One `fastboot` at a time: a stray process from an earlier attempt holds the USB device.
* A boot loop is not fatal: every cold boot reopens the preloader window for about a second.

## Tailscale on the board (2026-12-05)

`scripts/tailstart.sh` runs from `inittab` and does three things in order: it waits for the network,
sets the clock, and starts `tailscaled` followed by `tailscale up`.

The clock matters because the board has no RTC and boots at 1970, which makes every TLS handshake
fail. `rdate` and NTP do not get through this router (TCP/37 and UDP/123 are closed), so the time is
taken from an HTTP `Date` header - the router itself answers one. With the clock right, `tailscale
up` reconnects silently from the state kept on the persistent UBIFS volume at
`/var/lib/bluetooth/tailscale`; the node shows up as `cannoli` on the tailnet.

The web UI for the speaker runs on the Proxmox server, not on the board: container
`cartridj-web` (192.168.100.20, port 8080) reaches the board over the tailnet and drives the ring and
the status page through SSH. The source is `tools/cartridj-web.py`.

## Home Assistant moved (2026-12-06)

HA now answers at **http://192.168.100.29:8123/**; the old `192.168.100.9` is gone. The power
script on the jump host (`/tmp/plug.sh`) had the old address baked in, so "power off/on" quietly
did nothing for a while — the unit never re-powered, the preloader never appeared, and slot B
looked unrecoverable. If a recovery stalls, check that script first.

The listener in `boot_alpine.sh` also misses the preloader window with its fixed sleeps. What
works reliably: start `select-b.py`, wait two seconds, power off, wait five, power on, then poll
its log for "uploaded" before `fastboot reboot`.

## The unit now boots our image on either slot (2026-12-06)

`select-b` is not a flag but a payload: it is uploaded through BL2 at power-on and makes the
loader take slot B **once**, so every plain reboot used to fall back to slot A and FireOS. The
fix was to stop fighting the loader: `boot_a` and `boot_b` now carry the same Alpine kernel and
ramdisk, and `system_a` and `system_b` carry the same squashfs.

```
fastboot flash boot_a   bundle/boot_b.img
fastboot -S 4M flash system_a rootfs-final.squashfs
fastboot -S 4M flash system_b rootfs-final.squashfs
```

Verified with a real power cut, not a warm `fastboot reboot`: the unit came up in Alpine on its
own. `select-b` is no longer part of the normal flow.

**FireOS is no longer on the device.** The stock images are kept in
`~/echo/cannoli-os-builder/work/bundle/` (`system_a.img`, `boot_a.img`) and can be flashed back
the same way if the unit ever needs to return to stock.
