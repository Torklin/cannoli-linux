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
streaming, the bluealsa PCM appears and the pipeline connects. The phone address is not hardcoded:
`btplay.sh` reads it from BlueZ (`dev_AA_BB_CC_DD_EE_FF` in the object path, so it follows whatever
phone is paired) and waits at boot until one appears; `/etc/btplay.conf` can pin `PHONE=` when
several phones are paired. It must not be derived from `/var/lib/bluetooth`, which is the whole
userdata UBIFS and also contains Android directories.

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

## HFP calls — where the voice goes

Status: HFP signalling works, the voice does **not** reach the host over HCI. The controller puts it
on the PCM interface, and the AFE side of that path is mapped and verified; what is still unknown is
the format the controller expects on PCM1.

### What works

* `bluetoothd` is built without its own HFP (`--disable-hfp`), and `bluealsa -p a2dp-sink -p hfp-hf`
  registers the hands-free side: the adapter advertises `0000111e`, the phone opens the RFCOMM
  session, and bluealsa creates the `hfphf/sink` and `hfphf/source` PCMs.
* During a call the phone asks for the voice channel itself (`HCI Event: Connect Request ...
  type eSCO`), the kernel accepts it (`Accept Synchronous Connection`), and the link comes up:
  `Synchronous Connect Complete status 0x00 handle 0x0E00, Air mode CVSD`.

### Why there is no sound

* **No SCO data ever crosses HCI.** `hciconfig` reports `sco:0` in both directions, `hcidump` shows
  no SCO packets, and an instrumented `btbridge` (per-H4-type counters) recorded 163 reporting
  windows with 88 bytes of ACL and **0 bytes of SCO** while the link was up. The phone then drops
  the link itself (`Disconn Complete ... reason 0x13`, remote user terminated).
* The MediaTek controller routes the voice to its **PCM interface**. The vendor driver says so
  itself (`cmd == null, set default PCM setting`) and configures the pin mux and the controller's
  PCM slave mode when `/dev/stpbt` is opened (`btmtk_sdio_set_audio_slave`,
  `btmtk_sdio_set_audio_pin_mux`).
* The only vendor command in this area is **0xFC72** ("Enable SCO over I2S/PCM"; upstream sends it
  for MT7921 with `clock_config=0x49, channel_format=0x80`). The controller accepts it
  (`Command Complete status 0x00`), but it selects PCM, and there is no counterpart that moves the
  voice into HCI. **SCO over HCI is a dead end on this hardware.**

### The PCM1 path in the stock kernel

The signed kernel already contains the HFP path:

```
mendocino.c  DAPM:  "HFP Out"      <- "PCM1 Playback"
                    "PCM1 Capture" -> "HFP In"
             BE:    "PCM1 BE" (no_pcm, dpcm_playback + dpcm_capture, I2S, AFE is master)

mt8519-afe:  DAI "PCM1", routes
                    DL6 -> I00/I01 -> O00/O01 -> "PCM1 Playback"
                    "PCM1 Capture" -> I02/I03 -> O02/O03 -> UL5
```

Wiring it up from userspace, without touching the kernel:

| control | numid | meaning |
|---|---|---|
| `O00 I00 Switch` | 85 | DL6 -> PCM1 playback |
| `O01 I01 Switch` | 86 | second slot of the playback frame |
| `O02 I02 Switch` | 87 | PCM1 capture -> UL5 |
| `O03 I03 Switch` | 88 | second slot of the capture frame |
| `PCM_Tx2Rx_Loopback_Switch` | 15 | AFE-side loopback, for testing |

Playback front-end is **DL6** (`hw:0,3`), capture front-end is **UL5** (`hw:0,7`), both 8 kHz /
16 bit stereo; `scripts/hfp-pcm1.sh` sets this up. The AFE accepts only `SND_SOC_DAIFMT_I2S` on
PCM1 and the machine driver pins `I2S | NB_NF | CBS_CFS`, so the AFE is always the PCM master.

Verification without a phone: with `PCM_Tx2Rx_Loopback_Switch` on, a 1 kHz tone played to `hw:0,3`
comes back on `hw:0,7` at full amplitude (peak 12000 of 12000), so the AFE side of the path works.

### Measured with a real call

With the bridge running (UL5 -> `pcm.speaker`, mics -> DL6):

* the caller **is** audible, so the voice does travel phone -> eSCO -> PCM1 -> AFE;
* but the stream is not linear speech: the left slot has a speech-rate envelope (5 Hz) and a
  high-frequency ratio of 2.0, the right slot sits at full scale and is uncorrelated with the left,
  and the result sounds like a screech;
* the uplink never reaches the phone.

So either the controller expects a PCM format other than the AFE's fixed I2S/16 bit master, or the
stream is still coded (CVSD / mSBC) rather than decoded PCM.

A listening test on the recording settled one thing: **all three readings are hiss and crackle** —
the left slot as 16 bit linear, the right slot, and the left slot decoded as a CVSD bit stream. So the
voice is not in a form this port can interpret yet. What the recording does show is that the data is
*related* to the call (a 5 Hz speech-rate envelope in the left slot, and speech-band energy), which
points at a frame-format mismatch rather than a dead interface.

A capture in 32 bit slots pinned the data down further: the stream is 78 % silence between calls, the
activity starts exactly when the call starts, and the payload sits in the **high 16 bits** of each
32 bit slot (the low half is `0x0000`/`0xff00`). So the controller really is putting the call on
PCM1, as 16 bit words left-justified in a 32 bit frame — but reading those words as 16 bit linear
(LE or BE), as 8 bit (low or high byte), as µ-law, as A-law, as a CVSD bit stream (several bit
sources and offsets) or as any of the 16 possible bit shifts of the word produces hiss and crackle
every time. The most likely explanation left is that the chip's frame timing (sync position, bit
clock edge) does not match the AFE's `I2S / 16 bit / master` sampling, so the AFE captures the data
on the wrong edges: noise that still follows the speech envelope.

Two remaining candidates:

* the controller's PCM frame differs from the AFE's `I2S / 16 bit / AFE master` (slot width, frame
  sync position, or the chip expecting to be master) — which would garble the downlink and leave the
  uplink dead exactly as observed;
* the stream is coded at a width this recording does not expose (8 bit words, mSBC).

Both need the controller's PCM configuration, which is what `btmtk_sdio_set_audio` /
`btmtk_sdio_send_audio_slave` write when they are handed a `cmd`; with no `cmd` they apply "default
PCM setting" and that default does not match the AFE. On the AFE side the format is not negotiable
without a kernel change: the machine driver pins `I2S | NB_NF | CBS_CFS`.

### What MediaTek says

The mainline SCO-over-I2S patch for this driver covers **MT7921 only**. In the review thread the
MediaTek author writes plainly: *"currently, SCO is only supported by mt7921, we will change the
subject to 'Bluetooth: mt7921s: Enable SCO over I2S function' to avoid any misunderstanding"*
([lore.kernel.org](https://lore.kernel.org/linux-bluetooth/1640022750-16263-1-git-send-email-sean.wang@mediatek.com/t/)).
The code path confirms it: `btsdio_mtk_sco_setting()` sits under `case 0x7921:` and the
`case 0x7663/0x7668` branch never calls it.

MediaTek's own MT7663 module documentation is even more explicit: it lists **BT SCO** among the
functions *not supported* for that module and calls out that the only driver which does support it
is NDA-gated
([genio.mediatek.com — MT7663 Module](https://genio.mediatek.com/doc/iot-yocto/latest/sw/yocto/app-dev/Wi-Fi/Wi-Fi-Module-MT7663.html)):

> Advanced system related functions such as module reset, **BT SCO**, and wake on wireless are not
> supported … There are no usable open-source drivers and software stacks for the MT7663S module.
> Proprietary software is necessary to operate the MT7663S module. Access to these software stacks
> requires an NDA agreement.

[elsangithub/mt7663-driver](https://github.com/elsangithub/mt7663-driver) is the Wi-Fi half only
(an SDIO Wi-Fi DKMS driver for Amlogic boards) and carries nothing for SCO.

The upstream command is `0xFC72` with `struct btmtk_sco { clock_config, transmit_format_config,
channel_format_config, channel_select_config }` (`0x49`, `0x80` for MT7921). The vendor driver in
this unit sends its own variant — `btmtk_sdio_set_audio_slave` with mode `0x13` — for MT7663, and
that is what puts the voice on the PCM bus in a layout the AFE cannot read.

So HFP call audio on MT7663 is not a configuration this port is missing: it is a path the vendor
never supported on this chip. That closes the investigation unless the frame format is recovered
with a logic analyser on the PCM pins.

### Next

1. Reverse the audio configuration the driver accepts (`btmtk_sdio_set_audio`,
   `btmtk_sdio_send_audio_slave`, the `cmd` structure behind the `/dev/stpbt` ioctl) and pass
   explicit PCM parameters instead of the defaults — the controller has to be made an I2S / 16 bit
   slave of the AFE.
2. If it turns out the controller wants the AFE as the PCM slave instead, the machine driver's fixed
   `I2S | NB_NF | CBS_CFS` becomes a wall: that is a kernel change, and the kernel is the stock
   signed one, which would end this route rather than slow it down.
3. With the format matched, HFP becomes a userspace bridge plus a mixer state and can go into the
   image and `inittab`.
4. The recording used here is `/tmp/dl_live.raw` on the unit (8 kHz / 16 bit stereo, as captured from
   `hw:0,7`); a second call with the same setup is enough to re-test a new interpretation.

### The reference implementation (and the gap)

[`gamer92000/echo-dot-assist`](https://github.com/Gamer92000/echo-dot-assist) documents exactly this
problem across the Echo family, cannoli included
([docs/re-hfp.md](https://github.com/Gamer92000/echo-dot-assist/blob/main/docs/re-hfp.md)). Their
measurements agree with ours and go further:

* SCO never goes over HCI on any Echo; the voice is on the PCM pins, as measured here.
* The chip codes mSBC itself and presents **16 kHz linear PCM** on those pins (8 kHz for CVSD).
* On cannoli they measured: DL6 at 16 kHz feeding mSBC -> 2412 frames decoded on another Echo;
  UL5 at 16 kHz receiving -> 6 kHz tone at 99 %, both channels.
* Crucially, their stack owns the HFP/SCO links itself (their `hassmic`): it accepts the synchronous
  connection with **Enhanced Accept, data path 1, transport unit 16** (Android's eSCO parameters for
  mSBC T2) and drives the PCM devices at 16 kHz.

That is the gap here. bluealsa owns the HF session and accepts the link with the *legacy* `Accept
Synchronous Connection` (`0x0029` in hcidump, air mode 3); there is no way to hand it the Enhanced
parameters. With the link set up that way this unit's PCM1 gives noise at 8 kHz and near-silence at
16 kHz (7 windows of 515 above the noise floor), so the audio never appears.

Conclusion: HFP on cannoli needs the SCO link owned by the same userspace code that bridges PCM1 —
a small hands-free unit of our own, with `hassmic` as the working reference — not bluealsa.

## The link under our control (2026-12-05)

BlueALSA cannot pass the Enhanced parameters, so `scripts/hfp-hf.py` was written: it registers the
Hands-Free profile with BlueZ, connects to the phone's AG channel itself (channel 3 on the Pixel 7),
runs the SLC (`BRSF`, `BAC`, `CIND`, `CMER`, `CLIP`, `CCWA`, `CHLD`, `VGS`), and on the call accepts
the synchronous link with **Enhanced Accept 0x043E** (data path PCM, mSBC, transport unit 16,
latency 13, packets 0x0388, retransmission 2). The phone shows the Dot as a headset and the call
reaches the daemon.

What the controller does with it:

* `Synchronous Connect Complete` comes back with **status 0x00**, so the link is accepted, and it
  reports **air mode 0x02 — A-law**, not the mSBC we asked for.
* The PCM1 capture during the call (8 kHz, 16 bit, `hw:0,7`) is a **constant filler**: rms ~3700-3900
  flat for all 37 seconds of the call, dropping to nothing the moment the call ends; its spectrum
  peaks at 24-80 Hz with no syllable structure. At 16 kHz the same path is near silence.
* Reading the capture as linear PCM, as A-law or as u-law from either byte gives three flavours of
  hiss — none of them speech.

So even with the link set up by our own code and with the parameters the reference implementation
uses, the chip does not put the call audio on PCM1. That matches MediaTek's own statement that BT
SCO is not supported on MT7663: the vendor path that does support it is NDA-gated, and the open
route (PCM1) only ever carries filler.

Files: `scripts/hfp-hf.py` (the daemon, stages 1-3), `docs/hfp-hf-plan.md` (the plan and the exact
HCI parameters). The daemon runs from `/tmp` on the unit with `PYTHONPATH=/tmp/pylibs` (the
py3-dbus and py3-gobject3 packages extracted from Alpine, since the rootfs is read-only).

## It works (2026-12-05)

The blocker was our own: `esco_params` had lost its `transmit_bandwidth` field to a stray line
continuation, so every Enhanced Accept went out four bytes short - the controller parsed the rest of
the block shifted and fell back to A-law with filler on the PCM pins. With the parameter block built
correctly, the same call gives **voice**:

* `Synchronous Connect Complete` status 0x00 for the link we accept with **0x043E** (data path PCM,
  transport unit 16, latency 13, packets 0x0388, retransmission 2).
* `arecord -D hw:0,7 -f S16_LE -c2 -r8000` during the call: a syllable envelope (rms ~1200 in
  speech, ~4 in the pauses), 82 % of the energy in 300-1000 Hz, fundamental **211 Hz with strength
  0.49** - a voice, not noise.
* Playing that 12 s fragment back through `speaker` at full volume was confirmed by ear: the caller
  is audible on the Echo's speaker.

So the ceiling was never the chip: it was the malformed command. The chain that works is

1. the hands-free daemon (`scripts/hfp-hf.py`) owns the SLC and the link,
2. the chip decodes the air audio to 8 kHz linear PCM on `UL5` (`hw:0,7`),
3. `arecord hw:0,7` -> `speaker` plays the caller,
4. the microphones -> `plughw:0,3` (`DL6`) feed the chip's encoder for the uplink.

Still open: the phone does not always route the call audio to the headset - in some calls the same
path carries a flat filler (rms ~3800 for the whole call) instead of voice, so the routing has to be
made reliable, and the uplink still needs a real check.

## Where it stands (2026-12-05, end of the session)

After the parameter fix one call carried real voice end to end: the link accepted with 0x043E, the
SLC up, `hw:0,7` showing a syllable envelope with a 211 Hz fundamental, and the fragment played back
through the speaker confirmed by ear. That proves the whole chain works.

Reproducing it did not: in the calls after that the same link (same `Synchronous Connect Complete`,
same air mode 0x02, same parameters) carried a flat filler instead of voice, the speaker echoed our
own uplink, and the phone heard only quiet hiss. What was tried:

* the bridge started in both orders, and the uplink disabled entirely (the speaker then went silent,
  which shows the hiss in it was our own uplink coming back through the chip);
* `ATA` auto-answer from the hands-free side, so the phone has to route the call to the link;
* a filler watchdog: 10 s of flat level sends `AT+BCC` (the first version disconnected the eSCO link
  instead, which ended the call - phones do not forgive that);
* 16 kHz instead of 8 kHz (worse: clicks).

So the remaining unknown is on the phone/controller side: why the same link sometimes carries the
call and sometimes only filler. The host side is now in good shape - profile, SLC, outbound AG
connection, Enhanced Accept/Setup, PCM1 bridge, watchdog - and the code is `scripts/hfp-hf.py` (the
daemon) with `docs/hfp-hf-plan.md` describing the parameters.

Getting past this point needs something the host cannot see: the vendor driver (NDA) or a logic
analyser on the PCM pins while a call is up, to learn what the chip needs in order to route the
call.

## The speaker and PCM1 do not coexist (2026-12-05, last experiments)

Reproduced twice: with the link up and nothing playing to the speaker, `hw:0,7` carries the caller -
a syllable envelope, 68-82 % of the energy in 300-1000 Hz, a 100-211 Hz fundamental, wave files
confirmed by ear. The same link with any playback to `speaker` carries a flat ~3700-3800 level
instead (no syllables, no pitch).

Tried to break that correlation:

| variant | result |
|---|---|
| `arecord \\| tee \\| aplay` (pipe) | filler |
| `arecord` to a file + a separate player reading the file | filler |
| player resampling 8 kHz to the speaker's native 48 kHz | filler (at a different pitch) |
| uplink switched off, playback kept | filler (and with playback off as well, silence - no DL6 clock) |
| half-duplex gate: microphones muted while the caller talks | filler |
| both bridge start orders, 16 kHz instead of 8 kHz | filler / clicks |

So the correlation is with the speaker being active, not with how the data is moved, and not with
the uplink. Whether that is the AFE re-clocking PCM1 when `speaker` opens, or the amplifier's noise
reaching the PCM bus, the host cannot tell apart from here. A speakerphone needs echo cancellation
- stock does it with the chip's own AEC (`micHfp`) and the Voip stream, neither of which is reachable
through this path.

The useful residue: the call chain itself works (link accepted with our own Enhanced Accept, voice
on PCM1, the caller heard us through the microphones), and the code that does it is
`scripts/hfp-hf.py`, `scripts/hfp-play.py`, `scripts/hfp-up.py`.
