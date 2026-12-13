# LDAC: where it stands

Status: **LDAC is negotiated but no audio is produced.** Everything else in the A2DP sink works
(SBC, AAC, aptX, aptX HD), so this document records exactly how far LDAC gets and what is left.

## What works

* PipeWire 1.6.8 (Alpine packages, installed under `/var/pw` for experiments) registers
  `/MediaEndpoint/A2DPSink/ldac`, and the phone lists LDAC as a selectable codec.
* The phone **configures** LDAC and BlueZ creates the transport:
  `/org/bluez/hci0/dev_.../sepN/fdN`, `Codec: 255`, `State: active`,
  `Configuration: 2d 01 00 00 aa 00 04 01` (Sony vendor `0x012D`, LDAC `0x00AA`, then the
  frequency/channel-mode bytes).
* PipeWire acquires the transport and writes to `hw:0,1` (`/proc/asound/.../status` shows
  `RUNNING`, owner is pipewire), the AFE switch `O04 I40` is on, the amp reports no fault.
* The same phone plays LDAC **fine on headphones** — the phone side is not the problem.

## What does not

No media frames reach the codec. This was proven by instrumenting the plugin
(`LDACDBG` logs in `codec_start_decode()` / `codec_decode()`): the functions are never called,
while the graph is running and the transport is active.

The same symptom appeared with **bluez-alsa**: it registered `A2DP/LDAC/sink/1,2`, the transport
went active, and the bluealsa PCM returned **0 bytes** at 48, 88.2 and 96 kHz. Two independent
audio stacks behaving identically means the problem sits below the audio stack (A2DP stream or the
HCI bridge), not in the decoder.

## Fixes that were needed and are worth keeping

1. **MTU clamp.** PipeWire calls `codec->init(..., transport->write_mtu)` *before* the MTU is
   known, so LDAC's encoder init got `mtu = 0` and failed with `LDACBT_ERR_ILL_MTU_SIZE`. The
   plugin now clamps `mtu < 679 → 679`.
2. **Decoder prototypes.** Alpine's `libldac-dev` header has the encoder API only; the plugin was
   compiled with implicit declarations for `ldacBT_init_handle_decode` / `ldacBT_decode`. Build it
   with Sony's header from open-vela (`ldac-header`), which declares the decoder, and link
   `libldacBT_dec.so.2` built from `github.com/open-vela/external_libldac`.
3. **Frequency range.** hw:0,1 runs at 48 kHz only; the phone picked 88.2 kHz. The advertised LDAC
   capabilities are now restricted to 44.1/48 kHz.
4. **Opus must be dropped**, otherwise Android picks Opus over LDAC.
   `bluez5.codecs = [ sbc aac aptx aptx_hd ldac ]` in WirePlumber's `monitor.bluez.properties`.
5. **Only one A2DP host at a time**: with bluealsa running, PipeWire's endpoints lose the race and
   the phone connects to bluealsa instead — testing LDAC requires bluealsa to be stopped.

## Next steps

1. **See the traffic.** `hci_vhci` on this kernel does not create `/dev/vhmon`, and `btbridge`
   (which relays `/dev/stpbt` ⇄ `/dev/vhci`) is a binary without sources, so `btmon`-style tracing
   is unavailable. Options: obtain the bridge's source and log packet types, or put a USB Bluetooth
   dongle on a PC and use it as a reference LDAC sink (a phone that plays LDAC into that sink
   proves the phone transmits).
2. ~~**Suspect: the bridge's throughput.**~~ **Ruled out (2026-12-12).** The phone was set to
   send LDAC at **330 kbit/s** — well below aptX HD, which passes on the same bridge — and the
   result was still silence. Bandwidth is therefore not the cause; it is the framing or the
   codec configuration that differs, not the rate. Do not start from this hypothesis again.
3. **Check the LDAC capability bytes** against AOSP's `a2dp_vendor_ldac_build_codec_caps()`: the
   structure is vendor id (4), codec id (2), frequency mask (1), channel-mode mask (1) — the phone
   accepted our configuration, so this is the least likely remaining cause.

## Measured: the link carries nothing (2026-12-12)

With LDAC negotiated and the transport `active` (`Configuration: 2d 01 00 00 aa 00 04 01`,
Sony `0x012D`, LDAC `0x00AA`), the HCI ACL counter was sampled five seconds apart:

```
before: 75843   after: 75843   delta: 0
```

Not a single ACL byte. aptX HD on the same unit, same bridge, same phone moves that counter.
So the frames never reach the HCI layer at all — the loss is **in `btbridge` or below it**,
not in BlueZ and not in the decoder. Combined with the earlier experiment (LDAC forced to
330 kbit/s was equally silent) this rules out bandwidth as well as the audio stack.

What this leaves: the phone believes it is streaming while the relay does not deliver, which
points at the A2DP stream setup over L2CAP rather than at the media path. The next measurement
should be the same counter during aptX HD playback, recorded side by side, and then packet
counts inside `btbridge` if its sources can be obtained.

## The counter, three codecs side by side (2026-12-12)

`hciconfig hci0` counts ACL packets, not bytes. Sampled on the same unit, same phone, same
bridge:

```
aptX      576 packets / 4 s     music plays
AAC       215 packets / 5 s     music plays
LDAC        0 packets / 5 s     silence, transport "active"
```

So the bridge carries standard codecs and aptX without trouble, and LDAC produces no packets at
all while the transport claims to be running. That makes LHDC, another vendor codec with its own
AVDTP framing, a poor bet: it would go through the same path that drops Sony's packets. Opus was
the one standardised candidate left and this phone does not offer it over A2DP.

## Root cause found: BlueZ refuses to configure the LDAC transport (2026-12-12)

bluealsa's own log, at `--loglevel=info`, on every attempt:

```
E: Transport already configured: /org/bluez/hci0/dev_.../sep5/fd0
E: Couldn't set A2DP configuration: GDBus.Error:org.bluez.Error.Failed: Resource temporarily unavailable
E: Couldn't select codec: LDAC: I/O error
```

So the phone configures LDAC, the transport exists and reports `active`, and then bluealsa cannot
set the configuration because BlueZ answers "already configured" with `EAGAIN`. No
configuration, no decoder, no media packets — which is exactly the zero ACL packets measured
above. aptX does not need this step, which is why it works on the same bridge.

This is the stale AVDTP state bug fixed upstream in BlueZ (`audio: Fix stale AVDTP connecting
state`): after a failed or interrupted attempt the stream endpoint stays configured, and every
later attempt fails until the pairing is rebuilt.

Ways forward, in order of cheapness:

1. **Re-pair the phone** (forget the unit on the phone, remove it on the unit, pair again) and
   select LDAC as the first thing. This is the known workaround.
2. **Newer BlueZ.** Alpine v3.24 carries `bluez-5.86-r2`; the fix is in newer releases.
3. Give `btbridge` sources and trace whether the transport is also left half-open on that side.

Two side findings from the same session, worth keeping: bluealsa's storage defaults to
`/usr/var/lib/bluealsa`, which is read-only squashfs on this image (`--loglevel=info` reports
`Couldn't save storage`); a `mount --bind /var/lib/bluealsa /usr/var/lib/bluealsa` makes it
writable. And the transport's negotiated rate must be matched by the reader: LDAC at `04` in the
configuration byte is 44.1 kHz, at `20` is 48 kHz.

## BlueZ 5.88 tested, no change (2026-12-12)

Alpine edge carries `bluez-5.88-r0` against the installed `5.86`. It was installed into a throwaway
root (`apk add --root /tmp/btz/root -X .../edge/main bluez`), started in a chroot with `/proc`,
`/sys`, `/dev`, the D-Bus socket and `/var/lib/bluetooth` bind-mounted, so bonds stayed intact and
the image was not touched.

Result: the same behaviour. LDAC negotiates (`Configuration: 2d 01 00 00 aa 00 20 01`), the
transport reports `active`, the reader is open, and the ACL counter still does not move; bluealsa
reports `BT read error: Connection aborted`. So the stale-AVDTP fix, if 5.88 carries it, is not
what is wrong here.

Rolled back to 5.86 and the stock chain (bluealsa without LDAC, pairing agent, btplay) — aptX HD
plays again. The next real lead is below the audio stack: packet-level tracing inside `btbridge`,
which needs its sources.

## BlueZ master + bluealsa 4.3.1: incompatible, and where that leaves us (2026-12-12)

The fix that is not in any release (`8d20a62 audio: Fix service stuck connecting when stream is
released`, 2026-12-09) was built from master for armv7 and run in a chroot. It gets **further than
any release**: BlueZ now actually tries `SetConfiguration`, which the released versions never did.
It then fails because the newer daemon and our bluealsa 4.3.1 disagree about the endpoint API:

```
avdtp.c:handle_unanswered_req() No reply to SetConfiguration request
media.c:endpoint_reply() Endpoint replied with an error: org.freedesktop.DBus.Error.InvalidArgs
service.c:btd_service_connect() a2dp-source profile connect failed: Resource busy
```

So the phone connects and drops. A proper test needs **bluealsa 5.0**, which also carries LHDC v3 -
one build would answer both questions. That build is the blocker:

* on the unit: no compiler and ~120 MB free, not enough for build-base;
* on the laptop under `qemu-arm-static`: `apk` and `gcc` crash or leave a broken conftest, so
  `configure` fails with "C compiler cannot create executables".

Until a reliable armv7 build environment exists, LDAC and LHDC stay out of reach. The stock chain
(BlueZ 5.86, bluealsa 4.3.1, aptX HD) was restored and works.

## Building newer Bluetooth code on Proxmox (works)

The laptop was the wrong place: it sleeps and `qemu-arm-static` segfaults on `apk` and `gcc`. The
Proxmox host works, and this recipe is reproducible:

```sh
# on the host (Debian 12)
sudo apt-get install -y qemu-user-static binfmt-support
mkdir -p /opt/armbuild && cd /opt/armbuild
wget -q https://dl-cdn.alpinelinux.org/alpine/v3.24/releases/armv7/alpine-minirootfs-3.24.4-armv7.tar.gz -O mini.tgz
mkdir root && tar -xzf mini.tgz -C root
cp /etc/resolv.conf root/etc/resolv.conf
printf "https://dl-cdn.alpinelinux.org/alpine/v3.24/main\nhttps://dl-cdn.alpinelinux.org/alpine/v3.24/community\n" > root/etc/apk/repositories
sudo chroot root /bin/sh          # binfmt makes this native; `uname -m` answers armv7l
```

Inside: `apk add build-base alsa-lib-dev autoconf automake libtool pkgconf glib-dev dbus-dev git
linux-headers sbc-dev libldac-dev bluez-dev py3-docutils`.

### bluez-alsa 5.0.0 builds

```sh
git clone --depth 1 --branch v5.0.0 https://github.com/arkq/bluez-alsa /bluez-alsa
cd /bluez-alsa && autoreconf --install
./configure --enable-a2dp --enable-ldac --disable-hfp --disable-hsp --prefix=/usr
make -j4          # src/bluealsad, 687 KB
```

Note the daemon was renamed: it is **`bluealsad`** in 5.0, not `bluealsa`.

### What still blocks LDAC as a sink

`apk add libldac-dev` provides only `libldacBT_enc` and `libldacBT_abr` - encoders. A sink needs
`libldacBT_dec.so.2`, which Alpine does not package. Building it from
`github.com/open-vela/external_libldac` with a plain `gcc -shared src/*.c` fails on undefined
`reconst_*` symbols, so that library needs an actual port, not a compile. LHDC v3 in bluealsa 5.0
has the same shape: the codec is there, the decoder library is not.

So the honest ceiling for this unit today is **aptX HD**, and everything above it needs someone to
port a decoder library before BlueZ even enters the picture.

## The full stack works and LDAC still carries nothing (2026-12-12, final)

Everything that could be wrong above the bridge was fixed and the measurement did not move:

* **BlueZ master** (with the unreleased December 9 fix) - endpoint registered, no `InvalidArgs`.
* **bluez-alsa 5.0.0** built with `-D_HAVE_LDAC_DECODE`, so `a2dp-sink: SBC, LDAC` - the codec the
  released packages do not offer.
* **libldacBT_dec.so.2** built from `open-vela/external_libldac` with
  `-D_32BIT_FIXED_POINT -D_DECODE_ONLY`, compiling `ldaclib.c` + `ldacBT.c` the way its own
  `gcc/libldacBT.mk` does (the other sources are included by `ldaclib.c`; compiling them separately
  is why the first attempts failed).
* `ldacBT-dec.pc`, `ldacBT-enc.pc`, `ldacBT-abr.pc` written by hand, because bluealsa probes those
  three pkg-config names and Alpine ships none of them.

With that stack the phone negotiates LDAC (`Configuration: 2d 01 00 00 aa 00 04 01`), bluealsa's
log stays **completely empty** - configuration accepted, no error - and the ACL counter still moves
by 2 packets in five seconds instead of hundreds.

That closes it: the loss is in `btbridge` or below, in how it carries Sony's A2DP stream. No
userspace version of BlueZ or bluealsa can fix that. Either the bridge gets sources and a fix, or
LDAC and LHDC stay off this unit. aptX HD remains the ceiling, and it works.

## Trying to see inside btbridge (2026-12-12)

Two attempts, both blocked by how the bridge is built:

1. **`LD_PRELOAD` shim** (`tools/btbridge-h4tap/h4tap.c`) that counts H4 packet types on the
   descriptors crossing the bridge. It compiles and loads, but btbridge is a **statically linked
   Go binary** (`go1.27.4`, no dynamic section), so it makes syscalls directly and libc interposition
   never runs. The shim is kept in the tree because it works for any dynamically linked relay, and
   because it documents the idea.
2. **`strace`** from the Alpine armv7 chroot. It needs `libdw.so.1` (elfutils), which the unit does
   not carry, and shipping the library set alongside it was not finished. `strace` also needs to be
   started as the bridge's parent, so the bridge would have to be re-parented at a moment when the
   adapter is already down.

The remaining way to see whether the chip hands LDAC media to userspace is a syscall tracer that
works on a static Go binary, or the bridge's own sources with a log line. Nothing above the bridge
can be changed further - BlueZ master, bluealsa 5.0 and a real LDAC decoder were already built and
made no difference to the ACL counter.

## LHDC: what is actually missing (2026-12-12)

Researched while the LDAC question was still open, and the answer is different from LDAC in a way
that matters.

* **LHDC v5 exists and the phone has it.** Savitech's codec, up to 1 Mbit/s, 96 kHz; Android 17
  added LHDC v5 support for Pixel phones.
* **bluez-alsa does not support LHDC v5.** `src/a2dp-lhdc.c` handles v2 (refused), v3 (decoded) and
  v5 with an explicit `error("LHDC v5 is not supported yet")`, in **both** v5.0.0 and master.
* **A v5 decoder exists in the open**, contrary to what the packaging situation suggests:
  `sprlightning/liblhdcv5dec` builds on armv7 with a two-line stub for `common/bt_trace.h`
  (`LOG_DEBUG`/`LOG_INFO`/`LOG_WARN`/`LOG_ERROR` are the only things it needs) and exports
  `lhdcv5BT_dec_init_decoder`, `lhdcv5BT_dec_decode`, `lhdcv5BT_dec_deinit_decoder`.
* **The API does not match.** bluealsa expects the Savitech SDK shape:
  `lhdcBT_dec_init_decoder(&config)` (one argument, no handle), `lhdcBT_dec_decode(frame, len, pcm,
  &out, 24)`, `lhdcBT_dec_deinit_decoder(NULL)`, `lhdcBT_dec_strerror(rv)`. The open library wants
  an explicit handle. A thin shim can bridge that, but it only helps for **v3**, because the v5
  branch in bluealsa never reaches a decoder.

So LHDC is blocked one level earlier than LDAC: not by the bridge, by missing v5 support in bluealsa.
Making it work means patching `a2dp-lhdc.c` to parse the v5 configuration and drive the v5 decoder -
a real feature, not a build flag.

## Who implements what, as of 2026-12-12

Checked all three stacks in current source, not from packaging:

| stack | LHDC v3 decode | LHDC v5 decode |
|---|---|---|
| bluez-alsa 5.0 / master | yes | **no** - `error("LHDC v5 is not supported yet")` |
| PipeWire master (`a2dp-codec-lhdc.c`) | - | **encode only** - the only call is `lhdcv5BT_encode()` |

So PipeWire does have an LHDC v5 codec, but as a **source** (sending to headphones), not as a sink.
No open project currently implements an LHDC v5 **sink**. That is why the codec cannot simply be
"enabled": the receiving half does not exist anywhere yet.

An open v5 decoder does exist (`sprlightning/liblhdcv5dec`, builds on armv7 with a stub for
`common/bt_trace.h`) and exports `lhdcv5BT_dec_init_decoder/decode/deinit_decoder`. Writing a sink
means either patching `a2dp-lhdc.c` in bluealsa, or registering an A2DP endpoint directly with
BlueZ's Media API and feeding that decoder: read RTP from the transport fd, decode, write PCM to
ALSA. Both are real implementations, of the same order as adding a codec to a media stack.

Until one exists, LHDC stays off this unit regardless of btbridge - the bridge question for LHDC
has never even been reached.

## Correction: the first LHDC "decoder" was a stub; a real one exists (2026-12-12)

`liblhdcv5dec` (sprlightning) builds, but it does **not decode**: its source logs
`"Decoder initialized with sine wave"` and returns `generate_sine_sample()`. It is an API
placeholder for testing negotiation. Claiming it was a decoder was wrong.

The real implementation is **`WillyBilly06/LHDC-V5-Decoder`**: a from-scratch, portable C decoder
for LHDC V5, written to run on an ESP32 inside a Bluedroid A2DP **sink**. It contains entropy
decoding (`lhdc_entropy_dec.c`), an IMDCT (`lhdc_imdct.c`), tables, and an `a2dp_integration/`
plus a complete `WROVER_A2DP_Sink` example. Its API:

```c
size_t lhdc_dec_get_workspace_size(uint32_t sample_rate, uint8_t frame_duration);
lhdc_decoder_t *lhdc_dec_init(void *workspace, const lhdc_dec_config_t *config);
void lhdc_dec_deinit(lhdc_decoder_t *dec);
```

Also worth knowing: **bluealsa 5.0 already carries the LHDC v5 capability code** -
`a2dp_lhdc_v5_t`, `a2dp_lhdc_v5_caps_intersect()`, `a2dp_lhdc_v5_source` - and refuses only in the
decode path (`error("LHDC v5 is not supported yet")`). So the work is not "add a codec from scratch",
it is "wire a decoder into an existing v5 branch".

And BlueZ's Media API documents `RegisterEndpoint` with `UUID`, `Codec` and `Vendor` (company ID and
codec ID tuple), so a standalone LHDC v5 sink endpoint is also possible without touching bluealsa at
all - `endpoint.register <UUID> <codec:company>`.

Summary of the real state:

| piece | status |
|---|---|
| LHDC v5 decoder | exists, portable C, ESP32-oriented (`WillyBilly06/LHDC-V5-Decoder`) |
| LHDC v5 sink in bluealsa | v5 caps/negotiation present, decode path stubbed |
| LHDC v5 sink in PipeWire | encode only |
| LHDC v5 on the phone | yes (user confirmed) |
| btbridge with LHDC | untested, unreachable until a sink exists |

## The advertised LHDC v5 capabilities are byte-correct (2026-12-12, late)

Captured the real AVDTP exchange with a preload shim on bluetoothd (`tools/hcidump`). The phone
sends `GET_ALL_CAPABILITIES` for all eight SEPs, and BlueZ answers with:

```
07 0f 00 ff | 3a 05 00 00 35 4c | 34 02 06 30 11 00 00
type 7 len 15 | vendor 0x053A, codec 0x4C35 | caps
```

Caps decoded against the AOSP reference: `34` = 96k|48k|44.1k, `02` = stereo, `06` = 24|16 bit,
`30` = max 900k / min 64k, `11` = version 1 with 5 ms frames, then features and reserved. That is
exactly `a2dp_vendor_lhdcv5_build_codec_caps()` - 15-byte capability, 13-byte codec info.

So the advertisement is right, the phone asks for it, and the phone still lists only SBC and LDAC.
Whatever remains is on the phone's side of the negotiation, not in what this unit sends.

Tools left behind for the next attempt:

* `tools/hcidump/hcidump.c` - preload shim for bluetoothd that dumps any HCI/L2CAP write containing
  the LHDC codec id. Note that bluetoothd writes to a raw HCI socket **without** the H4 type byte,
  so filtering on `0x02` silently drops everything.
* `tools/lhdc-sink/ref/` - the bluealsa sources that were patched, plus `bluetooth-a2dp.h` with the
  corrected byte-aligned `a2dp_lhdc_v5_t`.
* `docs/lhdc-sink-design.md` - the decoder API, the frame framing and the patch plan.

## Phone-side view (adb, 2026-12-12 night)

Connected the Pixel 7 (Android 17, `CP4A.261205.008.B2`) over adb and read its Bluetooth stack log.
Two findings that no amount of work on the unit could have produced:

1. **LDAC never leaves the phone because its encoder fails.**
   ```
   a2dp_vendor_ldac_encoder.cc:328 a2dp_vendor_ldac_feeding_reset: PCM bytes per tick 7680
   a2dp_vendor_ldac_encoder.cc:458 a2dp_ldac_encode_frames: LDAC encoding error: -1 api_error = 1000
   ```
   Thousands of these, one per frame. This happens at 96 kHz **and** after capping the sink to
   44.1/48 kHz - the negotiation follows our capabilities (`Configuration: 2d 01 00 00 aa 00 10 01`,
   48 kHz stereo), the phone reports `BTAV_AUDIO_STATE_STARTED`, feeds 7680 PCM bytes per tick, and
   then every `ldacBT_encode` call fails. So the ACL counter reading zero was never the bridge
   dropping data: there was nothing to drop.

2. **LHDC is not even considered.** The log contains no LHDC decision at all - not a rejection, not a
   match failure, nothing. The phone asks for our SEP capabilities (confirmed from the unit side),
   and then simply never lists the codec.

Both point the same way: what remains is inside the phone's A2DP source, not in the unit's
capabilities or in the bridge. The unit's side is done - decoder, patched daemon, byte-correct
capabilities, verified over the air.

Worth recording for whoever continues: the LDAC encoder error appears even though the phone's own
headphones work with LDAC, so it is specific to this sink. The next thing to compare would be what a
working sink does differently at the L2CAP/AVDTP level (MTU, delay reporting), not the codec caps.

## Neither available phone can send LHDC (2026-12-13)

Second phone tried, a Pixel running LineageOS: no LHDC at all. So both test devices are dead ends as
senders:

* Pixel 7, Android 17 `CP4A.261205.008.B2` - `LHDCV5: 5002` appears in the framework's
  `codecConfigPriorities`, but `mCodecsSelectableCapabilities` for our sink lists only LDAC and SBC.
  Both LHDC SEPs (v3 and v5) are queried and then dropped, with no log line at any level.
* Pixel with LineageOS - the codec is absent entirely.

The unit is ready and **unverified**: `a2dp-sink` advertises SBC, LDAC, LHDC v3 and LHDC v5, the v5
capabilities are byte-identical to what AOSP builds, and a real decoder is linked in. What is missing
is a sender. A Xiaomi/Redmi/POCO device (LHDC is standard there) would settle it in one connection:
if LHDC appears and plays, the sink works; the decoder log then shows packets and frames.

Until such a device is available, LHDC stays implemented but untested end to end.

## LHDC v5 works end to end (2026-12-13)

Confirmed on the unit with a Pixel 4a on LineageOS 24 (Android 17):

```
Transport codec: LHDC-v5, 48000 Hz, 2 channels
Decoder:         gen=240 ch=2 bd=32 sr=48000 dur=5   (frames flowing)
CONCEAL frames:  0
ACL packets:     29118 -> 29441 in 3 s (~108/s)
```

Three separate faults had to be fixed to get here. All three are now known:

### 1. The capability blob had the wrong layout and the wrong length

`A2DP_ParseInfoLhdcV5()` in AOSP (`system/stack/a2dp/a2dp_vendor_lhdcv5.cc`) parses:

```
P0-P3 vendor id (LE)   P4-P5 codec id (LE)
P6    sampling frequency (mask 0x35)
P7    bits per sample (0x07) | max bitrate (0x30) | min bitrate (0xC0)
P8    version (0x0F) | frame length type (0x10)
P9    features
```

and requires `losc == A2DP_LHDCV5_CODEC_LEN`, which is **13** - the count includes the LOSC, media type and codec type bytes, so the capability payload after the two type bytes must be **11 bytes** (6 vendor info + 5). bluealsa's original struct had a channel mode byte that does not exist for v5, plus three reserved bytes, giving losc 15. The phone said so itself: `A2DP_ParseInfoLhdcV5: wrong length 15`. After fixing both, both test phones immediately listed LHDC.

### 2. The frame stream was skipped by one byte

A captured payload:

```
08 | 00 | 7d 04 | 43 e9 ...
     ^    ^
     |    frame header: 0x047d -> low 10 bits = 125 -> 250 byte frame
     sequence byte
```

`stream = payload + 2` already lands on the first frame header; the reference integration's extra `off = 1` applies only when the media header has not been consumed. Skipping it made the decoder chew on `04 ...`, which produced `LHDCV5_DEC: CONCEAL ... clipframes=1` and audible garbage. With `off = 0` the conceal count went to zero and the audio became correct.

### 3. The audio path needed bluealsa 5.0's own players

bluealsa 4.3.1's ALSA plugin cannot talk to bluealsad 5.0: `Incorrect variant for 'Volume': a != q`. Use `utils/aplay/bluealsa-aplay` from the same build instead:

```sh
bluealsa-aplay --pcm=speaker
```

### Deployment that worked

```
/tmp/lhdcdeploy/bluealsad        # patched, --all-codecs
/tmp/lhdcdeploy/bluealsa-aplay   # from the same build
LD_LIBRARY_PATH=/tmp/lhdcdeploy
chroot /tmp/btz/root bluetoothd  # BlueZ master, carries vendor SEPs
```

Everything lives in `/tmp` and disappears on reboot; installing it into the image is the next step.

## What went into the image (2026-12-13)

The voice image now ships the patched Bluetooth audio stack, so none of it has to be started by
hand:

| file | what it is |
|---|---|
| `/usr/bin/bluealsad` | bluealsa 5.0, `--all-codecs`: SBC, AAC, aptX, aptX HD, LHDC v3, LHDC v5 (no LDAC) |
| `/usr/bin/bluealsa-aplay` | player from the same build, `--pcm=speaker --volume=software` |
| `/usr/lib/liblhdcv5dec_real.so` | the LHDC v5 decoder (WillyBilly06, built for armv7) |
| `/usr/lib/liblhdcBT_dec_stub.so`, `liblhdcBT_enc_stub.so` | Savitech API stubs so bluealsa links |
| `/usr/lib/libaptx.so` | libopenaptx 2.0 (arkq), the API bluealsa 5.0 expects |

`/etc/bt-start.sh` starts `bluealsad` instead of the stock `bluealsa`, waits for bluetoothd before
registering the pairing agent, and runs `bluealsa-aplay` instead of the old `btplay.sh` pipeline.
LDAC is dropped on purpose: no phone here can encode it (the Pixel's encoder fails every frame), so
advertising it only offered a codec that ends in silence.

### Volume

`bluealsa-aplay` cannot use the amplifier control: ALSA's simple-mixer layer does not expose
`Amp Gain Volume` (numid 75), so the default mixer path fails with `Couldn't open ALSA mixer: No such
device` and the volume stays at maximum. `--volume=software` makes the phone's AVRCP volume scale the
stream instead. That costs about one bit at half volume on a 32-bit stream, and it avoids fighting
`micd`, which already owns the amplifier gain for the assistant.

### Pairing needs trust

A phone that pairs but never connects shows up as `profiles/audio/a2dp.c:auth_cb() Access denied`.
Marking it trusted fixes it: `bluetoothctl trust <MAC>`. Worth automating for whatever pairs next.

## Why LHDC sits at ~400 kbps (2026-12-13)

Measured on the unit while playing through LHDC v5: 100 ACL packets per second of ~506 bytes, so
about **405 kbit/s**, and the figure does not change between 96 kHz and 48 kHz. That rules out the
link: a rate-dependent limit would have moved with the sample rate.

The ceiling is on the phone. LHDC is defined in tiers, and `LHDC-48K` (16 bit / 48 kHz) is specified
at about 400 kbit/s - the lowest tier, not Hi-Res. AOSP's own codec class makes that the default:
`A2dpCodecConfigLhdcV5::setCodecConfig()` starts at 48 kHz with **ABR (400 kbps)** even when the
sink advertises 192 kHz and 1000 kbps, which ours does (max 900k in the capability blob).

To go higher the phone has to be told to, with an app that reaches the hidden A2DP API - Codecobo
(github.com/myuverr/codecobo) exposes exactly this, including probing which LHDC bitrates the
sink accepts, and needs no root for the basic case. A Magisk module can also patch the stack on
Android 17 custom ROMs.

Practical expectation: even at 900 kbit/s the gain over SBC (~328 kbit/s) is small on a single small
mono driver. The measurement is still worth doing, because it separates "the phone is conservative"
from "the bridge cannot carry it".

## The bitrate stays at 400 kbps (final, 2026-12-13)

Tried the phone-side route as well: Codecobo installed, LHDC quality set to 900 kbps, Bluetooth
toggled, device re-paired. The stream is unchanged - the frame header stays `7d 04` (a 250 byte
frame), 100 packets per second, about 410 kbit/s. At 900 kbps a 5 ms frame would be 562 bytes.

So the phone's stack keeps its ABR target at 400 kbps. The app cannot change it: the hidden A2DP
codec API needs privileges, and Shizuku - which would supply them without root - could not be
started in this session (its `start.sh` is generated only through an in-app flow that a plain adb
session does not reach).

Worth noting for anyone who repeats this: **the link is not the limit here.** A 562 byte frame plus
headers is 576 bytes, well inside the 672 byte A2DP MTU, so the sink could carry 900 kbps. The unit
advertises max 900k correctly (`0x36` = 16|24 bit, max 900k, min 64k). Everything above 400 kbps is
a decision made on the phone.

Decision: LHDC v5 is implemented and proven on the unit; the remaining gap is on the phone side and
would need root/Shizuku or a patched ROM. Not worth pursuing further for a single mono driver.

## The real cause: ABR, because the bridge drops packets (2026-12-13, final)

The phone's own state dump settles it:

```
LHDC quality mode                : ABR
LHDC transmission bitrate (Kbps) : 400
Packet counts (expected/dropped) : 0 / 3785
```

The bitrate is not chosen, it is **negotiated downward by ABR**: 3785 packets had already been lost,
so the encoder keeps lowering the rate until the loss stops - which it does at about 400 kbit/s, a
250 byte frame, 100 packets per second. This explains every earlier observation at once:

* the figure does not move between 96 kHz and 48 kHz - it is a loss-driven equilibrium, not a rate;
* setting 900 kbps in Codecobo (with Shizuku running, so it really was applied) changes nothing,
  because ABR pulls it back as soon as the link starts dropping;
* LDAC behaved the same way, only there the loss was total (zero packets).

So the bottleneck is `btbridge`, the closed userspace relay between /dev/stpbt and /dev/vhci. Nobody
above it - BlueZ, bluealsa, the codec, the phone - can raise the ceiling.

Practical consequence: on this unit LHDC v5 runs at ~400 kbit/s and sounds roughly like SBC. That is
the hardware's limit, not a defect of the implementation.

## Replacing btbridge: how far it got (2026-12-13)

The plan was to replace the closed relay with our own (tools/stpbridge/stpbridge.c): create the
vhci device, set the controller address, then pump H4 both ways with 64 KB buffers.

What was learned:

* btbridge is "TECHO5's cmd/btbridge" - the sibling project `HuskerMinion/techo5-dot` names it in
  its payload builder, and that repo carries the MIT `cmd/wmtup` that brings the MediaTek combo chip
  up (SET_PATCH_NAME, SET_STP_MODE, the srh_patch handshake). So the chip bring-up is documented and
  open, and a replacement is not black magic.
* **But the vendor `hci_vhci` does not accept ioctls at all.** A brute force over every ioctl
  direction, every type byte 0x00-0xFF, every number 0-127 and sizes 4 and 8 returned `ENOTTY` for
  all of them. The module is loaded (`/proc/misc`: `137 vhci`, kernel 5.4.86-ab0013323246848) and
  `/dev/vhci` opens fine, yet nothing matches - so this kernel's hci_vhci creates devices some other
  way, and btbridge knows how.

That is the wall. A replacement relay needs that mechanism first, which means reverse engineering the
vendor module (or its source drop), i.e. a kernel-level project rather than an afternoon.

Worth recording alongside: btbridge itself sat at roughly zero CPU while streaming, so it is not
obviously the bottleneck either - the ~400 kbit/s LHDC ceiling may well be the chip, the SDIO link or
the radio, in which case a rewritten relay would change nothing.

The unit was restored to the stock chain afterwards (btbridge, bluetoothd 5.86, bluealsad --all-codecs,
bluealsa-aplay --volume=software), and plays again.

## The bridge, patched and measured (2026-12-13, closing)

The source turned up: btbridge is `cmd/btbridge` in [HuskerMinion/techo5](https://github.com/HuskerMinion/techo5)
(`main.go`, `h4.go`, `read.go`). Two things in it explain a lot:

* the vhci device is created by **writing the two bytes `ff 00`** to /dev/vhci, not by an ioctl - which
  is why the earlier brute force over every ioctl returned ENOTTY, and why a from-scratch relay could
  not bring the controller up;
* the stp side is read **1024 bytes at a time**, and when the driver answers with nothing the loop
  calls `wait()`, which is `select(2)` with a **50 ms** timeout (`read.go` explains the size: the
  vendor driver refuses reads larger than its own BT_BUFFER_SIZE and logs every refusal).

So the suspected ceiling was real and easy to attack. Two builds were made from that source and run on
the unit:

| build | change | packets / 10 s | phone |
|---|---|---|---|
| stock | - | ~1000 | ABR, 400 kbps, 1500-3800 dropped |
| fast  | wait 50 ms -> 1 ms | ~1103 | ABR, 400 kbps, 1540 dropped |
| fast2 | wait 100 us, read 2048 B | ~1048 | ABR, 400 kbps, 1403 dropped |

**Nothing moved.** Halving the polling latency and doubling the read size changed the rate by a few
percent and left the drop counter and ABR's 400 kbps target untouched. The userspace relay is
therefore not the limit; the losses happen below it, in the vendor driver, the SDIO link or the radio,
and ABR keeps the bitrate down because of them.

Final answer for the whole bitrate question: on this unit the Bluetooth audio path settles at about
400 kbit/s, no matter what runs above the chip or what the phone is told to do. LHDC v5 works, and it
sounds about like SBC, because both end up at a similar rate. Getting past it needs different
hardware, not different software.

The stock btbridge was restored afterwards and the unit plays again.

## Wi-Fi off does not fix it either (2026-12-13)

Because btmtksdio shares one SDIO bus and one radio between Bluetooth and Wi-Fi, and a MediaTek patch
notes that aggregation matters "especially while running Bluetooth concurrently", the next test was
to take Wi-Fi down for a minute and watch the phone's drop counter.

| condition | drops | bitrate |
|---|---|---|
| SBC, Wi-Fi up | 0 | ~328 kbit/s |
| LHDC, Wi-Fi up | ~44 per second | 400 |
| LHDC, Wi-Fi down | ~30 per second | 400 |

Turning Wi-Fi off cut the loss by about a third and changed nothing else: the bitrate stayed at 400
and packets kept disappearing. So the shared bus is a contributing factor, not the cause.

The picture that fits every measurement: this Bluetooth path carries roughly 330-350 kbit/s cleanly.
SBC sits just under that (zero drops), LHDC's lowest tier is 400 (drops), and since 400 is LHDC's
floor, ABR has nowhere lower to go and simply stays there. Nothing above the chip changes it - the
relay was tuned both ways without effect, and taking Wi-Fi away does not help either.

That is the end of the audio quality question for this unit: LHDC v5 works, and sounds like SBC,
because the radio path cannot feed it more than SBC needs.

Wi-Fi was restored automatically (wpa_supplicant + udhcpc; /etc being read-only makes udhcpc's
resolv.conf write fail, harmless).

## Close range and a fresh connection: still 400 (2026-12-13, closed)

Final check of the "is it the air" question. With the phone against the speaker and a fresh
connection - so ABR evaluates a clean link from scratch - the stream is 2004 packets in 20 s, about
405 kbit/s, and the decoder reports **zero conceal events**: the audio arrives whole, no gaps.

So the 400 kbit/s is not a response to loss. It is where the phone's LHDC starts, and it does not
probe upward from there. Two separate facts, which earlier got mixed together:

* **the link is fine at 400** - no concealment, clean sound, even at normal distance;
* **the phone will not go above 400** - its ABR floor, and neither Codecobo (target 900, Shizuku
  running) nor a reconnect makes it start higher.

That is why LHDC sounds like SBC: not because the speaker loses data, but because the phone encodes
LHDC at roughly the rate SBC already uses. Raising it needs a patched Bluetooth stack on the phone
(`su -c lhdc-mode 900` from prithic05/android17-lhdc-v5-universal), i.e. root, which this Pixel does
not have.

Speaker-side work is complete: LHDC v5 is implemented, plays cleanly, and cannot be made to sound
better by anything on this side of the link.

## The vendor sources and the coexistence control (2026-12-13, final)

Amazon's 6.5.7.1 drop turned out to carry far more than the kernel: unpacking `platform.tar` gives

* `kernel/mediatek/5.4/` - the tree the unit's modules are built against;
* `vendor/amazon/bluetooth/mediatek/mt76xx/driver/mt76x3/sdio/` - **the vendor Bluetooth driver's
  source** (`btmtk_sdio.c`, 202 KB, plus `btmtk_main.c`, `btmtk_drv.h`, `btif_audio_ts.c`, ...);
* `vendor/amazon/wlan/mediatek/driver/mt76x3/` - **the Wi-Fi driver's source**, 100 C files.

So the "no Bluetooth sources" note in the sibling project's docs applies to the stack (`net/bluetooth`),
not to the driver. Everything needed to reason about the radio path is public (GPL), and to patch it
one needs the two drops plus the unit's `.config` and `Module.symvers`.

What reading it settled:

* `MTK_RXDATA_SIZE` is 2000: one SDIO frame carries up to that many bytes and
  `btmtk_sdio_process_int_status()` walks **every** HCI packet inside it, so the receive path already
  batches - it is not one packet per interrupt;
* the driver never sets an SDIO clock, and `mmc0` runs at **200 MHz, 4 bits** while audio needs 55 KB/s
  - the bus is at 0.05% of its capability;
* there is no workqueue in the receive path (`queue_work`/`schedule_work`/`tasklet`: none), so all the
  SDIO work happens in the interrupt handler - which is what MediaTek's mainline batching commit was
  about, but at 200 MHz that cost is microseconds per interrupt.

**The coexistence control.** The MT7663 has hardware TDD Wi-Fi/Bluetooth coexistence programmed through
WMT. The vendor Wi-Fi driver exposes its state on a live unit with `iwpriv wlan0 driver "COEX_CONTROL 129"`
(`COEX_CMD_GET_INFO`), which prints:

```
CFG CoexIsoCtrl   : 0
CFG CoexModeCtrl  : 0
Rx BA Size        : 64
BT Profile        : A2DP_SINK
Protection Type   : CTS
InBand ARB mode   : ...
OutBand ARB mode  : ...
```

The syntax comes from `gl_wext_priv.c` and `nic_cmd_event.h` in the drop: `CMD_COEX_CONTROL` is
`COEX_CONTROL`, subcommands `COEX_CMD_GET_ISO_DETECT` 0x80 and `COEX_CMD_GET_INFO` 0x81; the only
set commands are 0x00 and 0x01, both about data RSSI. **The arbitration mode cannot be set from
userspace** - it comes from firmware and NVRAM. The Wi-Fi driver does read `/lib/firmware/wifi.cfg` at
init (plain `Key value` lines like `LdpcTx 1`), but no coex key is parsed from it, and `/lib/firmware`
is on the read-only squashfs anyway.

Conclusion: the ~400 kbit/s ceiling is the combo chip's firmware, not anything Linux above it. All of
it - codecs, bridge, phone settings, both drivers, SDIO, coexistence - has now been checked or read.

## Trying another firmware image (2026-12-13)

MediaTek's public firmware for this chip is `mediatek/mt7663pr2h.bin` (the vendor driver builds the file
name as `mt_%04x_patch_e%x_hdr.bin`, which is where `/lib/firmware/mt7663_patch_e2_hdr.bin` comes from).
Two public variants exist, and both are older than the unit's:

| image | size | build |
|---|---|---|
| the unit's | 278 558 | `2605082022c397f`, 2026-05 |
| `mt7663pr2h.bin` | 278 558 | `7663e2ccn04`, 2020-06 |
| `mt7663pr2h_rebb.bin` | 209 230 | `7663e2-1802`, 2019-09 |

The unit's file is the newest, and it is the same size as the 2020 one, so the two are builds of the same
image. `mt7663pr2h_rebb.bin` is a different baseband revision and much smaller.

Trying `_rebb` anyway, to have it measured rather than assumed: copied `/lib/firmware` to `/tmp`, put the
alternative blob in place, `mount --bind` over `/lib/firmware`, then `rmmod btmtksdio` / `insmod`, with a
watchdog to restore after four minutes. **The unit rebooted** while the driver loaded the image - the
mismatched firmware took the chip down - and came back by itself, because the real firmware is on the
read-only squashfs and a reboot is all it takes to restore it. The stock stack was up again within a
minute and the phone reconnected.

So the mechanism for swapping a firmware image works (bind-mount plus a driver reload), but there is
nothing newer to put there, and the one older variant that exists crashes the chip. Firmware is not a
lever on this unit.

The image file, incidentally, has no tunable tables: entropy 6.54 bits/byte (not compressed), 289
printable strings and none of them about A2DP, coexistence, ACL buffers or priorities - it is code, and
changing it would mean reverse-engineering ARM by hand.

## Three more ideas, checked (2026-12-13)

The suggestions that came up next were a vendor firmware image, SDIO runtime power management, and
moving the unit's Wi-Fi to 5 GHz. All three are now settled:

**The firmware is already Amazon's.** The unit runs `mt7663_patch_e2_hdr.bin`, build `2605082022c397f`
(2026-05), which is newer than anything MediaTek publishes (`mt7663pr2h.bin` is 2020-06,
`mt7663pr2h_rebb.bin` is 2019-09 and a different baseband revision, and loading it reboots the unit).

**SDIO runtime power management does not exist here.** `/sys/bus/sdio/devices/mmc0:0001:2/power/`
reports `runtime_status: unsupported`, so there is no autosuspend to turn off - the "the chip sleeps
between bursts" theory has no mechanism on this driver. The firmware-ownership (FW_OWN) handshake is
the driver's own, not Linux PM.

**5 GHz is not reachable.** The unit's Wi-Fi sits on 2412 MHz, and a full `iw dev wlan0 scan` from the
unit sees exactly one BSS: the 2.4 GHz one (`74:9d:79:98:0e:22`, SSID `MikroTik-516BA6`). No 5 GHz
BSSID appears at all, so the Wi-Fi cannot be moved out of the band it shares with Bluetooth. The
regulatory domain is `country 00` with a 792 byte `regulatory.db`, but 5170-5250 is listed as usable,
so this is not a missing-domain problem.

### The USB console

Worth writing down, because it is the way back when Wi-Fi goes: the unit exposes a USB CDC ACM console
(`/dev/ttyACM0` on the host, 921600 8N1). Root logs in with an empty password, so when a Wi-Fi change
cuts the network, the console restores it:

```
printf "iw dev wlan0 link; ...\r" > /dev/ttyACM0     # and read with: timeout 10 cat /dev/ttyACM0
```

The account on the laptop needed `uucp` membership (or `chmod 666 /dev/ttyACM0`) to open the device.

## aptX HD now decodes (2026-12-13)

While testing whether the link really tops out near 400 kbit/s, the answer turned out to be no - and
the reason was on our side.

**The measurement that settled it.** With a LineageOS phone sending aptX HD (576 kbit/s, 48 kHz,
24 bit, 9 ms packets) the phone reported `Packet counts (expected/dropped): 11391 / 0` over a hundred
seconds: **zero dropped packets at 576 kbit/s**. So the radio path carries well over 400; the LHDC
plateau is LHDC's own doing (its lowest tier is 400 and its ABR stops there), not a property of the
link.

**Why aptX HD was silent at first.** bluealsad was built with `/* #undef WITH_LIBFREEAPTX */`, so
`codec-aptx.c` compiled the legacy branch - `aptxhdbtdec_decodestereo()` from openaptx - which failed
on most packets (`Apt-X decoding error: No error information`), leaving music mixed with hiss. bluealsa
5.0 has a second, native branch behind `WITH_LIBOPENAPTX || WITH_LIBFREEAPTX` that calls
`aptx_decode_sync()` directly, and that one works:

```
./configure --enable-aac --enable-aptx --enable-aptx-hd --enable-lhdc \
    --with-libfreeaptx --enable-payloadcheck
```

The rebuilt daemon links `libfreeaptx.so.0` (already in Alpine's image) instead of the openaptx
wrapper, and aptX HD then plays with `decode errors: 0` and 1132 packets per 10 s.

**In the image.** `/usr/bin/bluealsad` is now that build (840 384 bytes, sha256 725f3feed59cd367...),
flashed and verified after reboot. `libaptx.so` is still there but no longer used by the daemon.

So the unit now has, by measured bitrate: aptX HD 576, LHDC v5 400, aptX 352, SBC 328 - and aptX HD is
the best of them.
