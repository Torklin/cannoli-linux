# Handoff — state of the port and what comes next

## What this is

Alpine Linux on an **Echo Dot 5 (`cannoli`, MT8519BAAV)** running the **stock signed kernel**
(`5.4.86-ab0013323246848`), slot B. Repo: `github.com/Torklin/cannoli-linux` (private). The
documentation index — one line per document — is in `README.md`; `rootfs.md` is the map of what
lands where on the device.

## Working today

* **Sound** — AFE/DPCM fix, `pcm.speaker` at 48 kHz, mixer `O04 I40 Switch`, speaker volume
  `numid=74` (−12 dB = 176).
* **Bluetooth** — `btbridge` (HCI over `/dev/stpbt` → `/dev/vhci`), `bluealsa` A2DP sink with SBC,
  AAC, aptX, aptX HD; `btplay` loops the captured stream to the speaker.
* **Microphones** — TLV320ADC5140 (bind `4-004c`), `hw:0,8`, 4 ch 48 kHz, ch1–3 live.
* **Tap gestures** — `tapd.py` counts 1/2/3 taps (10 ms windows, peak + rise + HF ratio,
  150 ms refractory, 900 ms series window) and runs an action (mute / HA webhook / command).
* **Wake word "Alexa"** — openWakeWord `alexa` on a host, fed by `stream48.py`; **the capture runs
  at half speed** (1 kHz tone arrives as 498 Hz), corrected with `x[::2]` then 48k→16k. After the
  fix the model scores 0.90–1.00 and `wake.sh` lights the ring and plays a chime.

## Open work, in priority order

### 1. The LED ring (in progress — the "correct" route)

The SCP co-processor owns the ring: writes to `/sys/class/leds/lp5036:*` are visible for a fraction
of a second and are then repainted (51 Hz of writes gives a red/blue flicker; unbinding `lp50xx`
does not stop it). See `docs/led.md` for the full evidence and the FireOS animation catalogue.

Where it stands:

* transport `/dev/tinysys_ipc_0..2` (driver `drivers/soc/mediatek/tinysys_ipc.c`);
* AP stack: `libace_ledmgr.so` → `libamf.so` → `libace_aipc.so`;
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

The link drops every 20–30 minutes. Since the 2026-12-04 image this is handled by
`scripts/wifi-watchdog.sh`, started from `inittab`: it re-runs `mt76-start.sh` when `wlan0`
vanishes, restarts `wpa_supplicant` when the association is lost, renews the lease, and keeps power
save off. It proved itself on the first boot after flashing (`no wlan0 - reloading the driver`).
See `docs/network.md`. Still open: a reboot leaves `/var` on tmpfs, and the driver's firmware
handshake takes ~80 s, so the first minute after a cold boot has no network.

### 3. HFP calls — the voice arrives on the PCM bus, not over HCI

`bluetoothd` (5.86, `--disable-hfp`) plus `bluealsa -p a2dp-sink -p hfp-hf` gets the HF session up
and the phone does request an eSCO link, but the controller delivers **zero SCO data over HCI**
(proved with `hcidump` and an instrumented `btbridge`: 0 SCO bytes in 163 windows). The voice goes
to the controller's PCM interface instead. The stock kernel already has the matching path — `PCM1
BE` and the `HFP Out`/`HFP In` widgets in `mendocino.c`, AFE `PCM1` fed from `DL6` and captured
through `UL5` — and `scripts/hfp-pcm1.sh` wires it up. Verified with a real call: the caller **is**
audible but heavily distorted, and the uplink never reaches the phone. Details, the mixer ids and
the open format question are in `docs/bluetooth.md`; the next step is the driver's audio
configuration struct (or decoding the stream as CVSD/mSBC). Not baked into the image yet.

### 4. LDAC

Documented in `docs/ldac.md`: the phone negotiates LDAC (`Codec: 255`, transport `active`) but no
media packets reach the host — proven by an instrumented `btbridge` (only 27–81 byte signalling
packets). Both PipeWire and bluealsa show the same, so the block is below the audio stack (the
controller/firmware). Not solvable in userspace as far as this port has got.

### 5. Web panel + LLM (idea, not started)

A small FastAPI service on the board (or on a server, with a thin agent on the board): device status,
Bluetooth, tap table, ring, Home Assistant connection, LLM endpoint, Wyoming satellite. References:
`Gamer92000/echo-dot-assist` (settings page `:28931`), `aslater3/LibreEcho` (control centre `:8080`),
`HuskerMinion/techo5`, `rhasspy/wyoming-satellite`.

## Infrastructure

* Laptop `192.168.88.238` (user `krivoboba`), HTTP server for pushing files:
  `cd ~/linuximg && python3 -m http.server 8777 --bind 192.168.88.238` → `http://192.168.88.238:8777/bt/`.
* Board `root@192.168.88.120`, key `~/boardkey`; serial console on `/dev/ttyACM0` via
  `~/linuximg/console.py @script` (run it with `sudo`; it holds the port, so kill it before
  preloader work).
* Helpers in `D:\projects\cartridj\tmp\`: `rsh.py` (run on the laptop), `rput.py`, `rget.py`;
  `RSH_PASS` for sudo.
* Power: HA host `ssh -p 8080 krivoboba@77.75.8.24`, `python3 /tmp/power.py off|on` — **polarity is
  inverted**: `off` powers the unit *on*, `on` powers it *off*.
* Stock images extracted from Amazon's OTA (`update-kindle-cannoli-NS6575_user_8349_*.bin`, a zip
  with `payload.bin`) with `payload_dumper`: `~/ota/stock/{boot,uboot,system}.img`.

## Flashing rules (learned the hard way)

* Only `system_b` is written; never touch `uboot_*`/`boot_*` for routine updates.
* `fastboot set_active b` **does not switch slots** on this unit; slot B is reached with the
  `select-b` payload and then a plain `fastboot reboot`. The unit now boots slot B by default.
* Slot A's FIT config (`cannoli-pvt-aluminum`) has **no ramdisk property** — a Linux image flashed
  into `boot_a` starts and dies in a 30 s watchdog loop.
* A 90 MB `system_b` must be written **first** and in 4 MiB pieces (`fastboot -S 4M`); the watchdog
  otherwise kills the write (`Status read failed (No such device)`), leaving a half-written volume.
* One `fastboot` at a time: a stray process from an earlier attempt holds the USB device.
* A boot loop is not fatal: every cold boot reopens the preloader window for about a second.
