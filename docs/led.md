# The LED ring

The ring is twelve RGB LEDs behind `lp5036:ledmod_0..11`, exposed by the `lp50xx` driver and
writable from Linux:

```
echo 255 > /sys/class/leds/lp5036:ledmod_0/red
echo 255 > /sys/class/leds/lp5036:ledmod_0/brightness
```

But the ring does not stay where it is put: a write is visible for a fraction of a second and then
the co-processor repaints it. Measured: 51 Hz of writes gives a visible red/blue flicker rather
than a red ring, and unbinding `lp50xx` (so the kernel driver is not involved) does not stop the
animation either.

## Who actually drives it

The SCP firmware. Its image (`scp_a`, the FIT we can read from `/dev/ubi0_16`) contains the whole
LED stack:

```
aceLedMgr_startAnimation      animationApi_setBeamHeading
aceLedMgr_setBeamHeading      animationResource_setBeamHeading
aceLedMgr_setBrightness       frame_getNumOfLeds
aceLedMgr_setAnimationBlendingAllowed
animagic                      Error Invalid led_hal_led_ic_cnt = %d
```

The AP side is a userspace stack, not a driver:

```
libace_ledmgr.so    aceAmf_openMsgChnTx / aceAmf_sendMsg / aceAmf_rpcSync
libace_aipc.so      aceAipc_rpcSync / aceAipc_subscribeEvent
libamf.so           amf_encode_hdr / amf_decode_hdr / amf_open_msg_send_channel
ledcontroller, ledctrl, ledctrl_aipc, aipc-send-request, aipc-probe   (FireOS binaries)
```

The transport underneath is `/dev/tinysys_ipc_0..2` (`drivers/soc/mediatek/tinysys_ipc.c`), a
shared-memory message queue: `write()` sends, `read()` receives.

So FireOS draws the ring like this: `ledcontroller` → AIPC/AMF → SCP `aceLedMgr`, which runs the
animations and drives the LED chip over its own I²C bus.

## What FireOS shows (from the stock system image)

`system/etc/led-resources/` holds 121 animations in Amazon's "animagic" format (frames of 12 LEDs
× RGB):

| State | Animation |
|---|---|
| idle | nothing (dark) |
| wake word / listening | `36.ntt-listening` — a blue beam travelling around the ring |
| thinking | `15.active-thinking` |
| talking | `2.active-talking` |
| volume | `volume_step-01 .. 30` |
| call | `13.call_outbound_dialing`, `18.call_outbound_ringing`, `19.call_connected`, `20.scone-active` |
| microphones off | `14.mics-off_start`, `27.solid_red` |
| other | `26.OTA_alert`, `17.factory-reset`, `33.btconnect`, `7.do_not_disturb`, `5.wait` |

That travelling beam is what the ring shows now, all the time: it is the firmware's own animation,
not something this port draws.

## The plan to take it over

Reverse the SCP protocol — the right fix, and a multi-session job:

1. **Transport.** `/dev/tinysys_ipc_*` is already there; the driver source is in the Amazon tree.
2. **AMF framing.** `libamf.so` holds `amf_encode_hdr`/`amf_decode_hdr`; the header layout and the
   channel database (`channel_dir`, `amf_generate_channel_id`) give the envelope.
3. **LedMgr commands.** `libace_ledmgr.so` names them (`startAnimation`, `setBrightness`,
   `setBeamHeading`, …); the SCP firmware has the same names, so the dispatch table can be found
   by cross-referencing the RISC-V image.
4. **Frames.** The animagic files in the stock image are plain frame data and can be replayed.

The SCP image from `/dev/ubi0_16` (`images/kernel-1`, 199 104 bytes) is readable and disassembles
with capstone (`CS_ARCH_RISCV`, `CS_MODE_RISCV32`) — but capstone desyncs on the compressed (RVC)
instructions here, so `llvm-mc -disassemble -triple=riscv32 -mattr=+c` is the tool to use; it
produces clean code. The image is linked at **base 0**, so a string at file offset 0x2d35b is
addressed as `0x2d35b`; taking the first `lui`/`addi` pair that materialises a string address lands
on the function that logs with it. The AMF header codec is `amf_encode_hdr` / `amf_decode_hdr`
(`0x177be` / `0x17984`); the `0x1c700` region cited in earlier revisions is `queue.c`, not AMF —
see the second-pass section at the end. The ring code is in the same image.

The `aceLedMgr` API is all in there:

```
0x26d15 aceLedMgr_init                      0x2c8df aceLedMgr_getLedState
0x2775c aceLedMgr_getMaxActiveAnimationCount 0x2d117 aceLedMgr_getActiveAnimations
0x284cb aceLedMgr_setBrightness             0x2da39 aceLedMgr_setBeamHeading
0x2897a aceLedMgr_getNumLeds                0x2df74 aceLedMgr_deinit
0x28e42 aceLedMgr_setAnimationBlendingAllowed 0x2df90 aceLedMgr_stopAnimation
0x2b34a aceLedMgr_getBrightness             0x2dfc0 aceLedMgr_updateAnimationData
0x2b7bf aceLedMgr_stopAnimation             0x2dfde aceLedMgr_updateLedConfig
0x2bc87 aceLedMgr_stopAllAnimations         0x2e489 aceLedMgr_startAnimationWithConfig
0x2c062 aceLedMgr_getBeamHeading            0x2ecb2 aceLedMgr_startAnimation
0x2d35b amf_decode_hdr                      0x28571 animagic
```

`aceLedMgr_stopAllAnimations` is the call that would hand the ring back.

A shortcut worth trying first: run FireOS's own tools (`aipc-probe`, `ledctrl_aipc`) instead of
writing a client. They are bionic binaries (`INTERP=/system/bin/linker`); with `patchelf` their
interpreter can point at an extracted linker and the whole `/system` tree can be bind-mounted from
the serial console, but they segfault even inside that chroot (tried: 67 libs, correct
interpreter, `/dev`, `/proc`, `/sys` bound). The image carries no `ld.config.txt` at all
(`/system/etc` holds only `public.libraries*.txt`), so the missing piece is Android's own runtime
(`/dev/__properties__`, the property area that `init` creates), not a linker config. Debugging
bionic under this musl userland is its own project, so the protocol route is the one to take.

Until then the ring keeps its firmware animation; the wake-word feedback is the chime (see
`docs/wakeword.md`), and the red flash works only while the writes are faster than the repaint.


## The transport, found (2026-12-05)

The AP↔SCP channel is **`/dev/tinysys_ipc_0..2`** (`drivers/soc/mediatek/tinysys_ipc.c`,
`CONFIG_MTK_TINYSYS_IPC=y` in the stock kernel). `write()` takes a plain payload and the driver wraps
it in its own header:

```c
struct tinysys_ipc_buf_header {          /* built by the driver, not by us */
	__le32 magic; __le16 checksum; u8 seqnum; u8 type; u8 flags; u8 reserved[2];
	__le16 payload_len; u8 payload[0];
};
```

The minor number is the consumer:

| node | consumer | for |
|---|---|---|
| `/dev/tinysys_ipc_0` | `IPC_CONSUMER_LED_CONTROLLER` | the LED controller |
| `/dev/tinysys_ipc_1` | `IPC_CONSUMER_PSEUDO_I2C_DRIVER` | I²C proxying |
| `/dev/tinysys_ipc_2` | `IPC_CONSUMER_MPC` | what `mpcAmf` uses on the Android side |

`read()` on these nodes fails with `EINVAL`, so only the write direction is usable as is.

FireOS's own path does not apply here: `libace_aipc.so` talks to **`/dev/aipc`**, and no aipc driver
exists in this kernel (`/proc/devices` has `tinysys_ipc` at major 246 and nothing else). The Android
`libamf`/`libace_aipc` stack therefore cannot run on this port, and the AMF header is built
dynamically (its size comes from libamf at init), so it cannot be replayed from static analysis
alone.

## What has been tried (2026-12-05)

A 20-byte command struct (`{u32 id; u32 args[4]}`, the size the LED client builds at `0x3b64`,
`movs r0, #0x14`) with `id = 0x0D` (`aceLedMgr_stopAllAnimations`, read from
`mpcClient_stopAllAnimations`: `movs r0, #0xd` then the shared builder at `0x3acc`, which rejects ids
above `0x15`) was written to `/dev/tinysys_ipc_0` and `/dev/tinysys_ipc_2`. Both writes are accepted
by the driver and **nothing changes on the ring**. So the payload needs the framing that `mpcAmf`
adds on top.

A third guess, a framed message (`5a5a5a5a | 0 | 1 | 2 | 20 | 0x0d`), was likewise accepted and
ignored.

## Disassembling the SCP image properly

The previous approach (capstone, then `llvm-mc` on a pre-split stream) desynchronises. What works is
wrapping the flat blob in a minimal ELF and letting `llvm-objdump` do the decoding:

```
python3 work/mk_elf.py scp-fw.bin scp.elf      # ELF32 RISCV, one PT_LOAD at vaddr 0, e_flags=+c
llvm-objdump -d --triple=riscv32 --mattr=+c scp.elf > scp.txt
```

That gives 65 568 lines with correct addresses and no decode errors, starting `0: j 0xc0` as the
image does.

Note on the API table in this document: the offsets listed are the **string** offsets (the `animagic`
entry is 0x28571 in the image, `aceLedMgr` 0x26d15), not function addresses - no 32-bit pointer
tables containing them exist in the image. The functions are found by the code that materialises
those string addresses.

Next step: find the SCP function that parses the consumer's payload (the LED controller consumer is
the natural anchor - it must validate the driver's header before dispatching a command id 0..0x15)
and read the layout of the 24-byte MPC/AMF envelope off it.

### Negative results from the same session

* **No aipc anywhere.** `/lib/modules/5.4.86/` on the unit holds only the Wi-Fi/BT modules
  (21 files, no aipc, no scp, no led), and `/proc/devices` has no aipc major. The Android
  `/dev/aipc` path cannot be opened from this port.
* **The LED strings are not reached by direct address materialisation.** Failing that, a wide
  `auipc`/`lui`+`addi` scan (`tools/scp-xref.py`) over the 65 507 decoded instructions found 125
  legitimate references into the 0x26000-0x2e000 data area, but **none** to `0x28571` (animagic) or
  `0x29ca3` (`led_hal_led_ic_cnt`), even with a nine-instruction window. Two readings are possible:
  the code reaches them through a base register loaded once per function (which the pair scan
  misses), or the image is not a single contiguous mapping at load time. The next attempt should
  follow the LED controller consumer's task in the firmware, not the strings.

## What the reference port does (2026-12-05)

`gamer92000/echo-dot-assist` does drive the ring on cannoli - "the ring live, frame by frame"
([devices/cannoli/README.md](https://github.com/Gamer92000/echo-dot-assist/blob/main/devices/cannoli/README.md))
- but it does so by **keeping Amazon's userland**: the port is a rooted stock image (stock kernel,
  Amazon's services, `INSTALL=cannoli-ubi`) with hassmic beside them, so Amazon's own
  `ledcontroller` and the LED co-processor are alive and the port drives them through Amazon's
  interfaces.

Their platform notes ([docs/re-platform.md](https://github.com/Gamer92000/echo-dot-assist/blob/main/docs/re-platform.md))
describe the older Echos only: on donut and biscuit the ring chip is an ISSI IS31FL3236 and the
kernel driver exposes `/sys/bus/i2c/devices/0-003f/frame`, a text interface of 12 x `RRGGBB` plus a
newline, which `ledctrl` and `libacehal_led.so` drive. **cannoli has nothing like it**: its four
chips (0x30-0x33 on i2c-0, all `lp5036`) expose only the standard lp50xx LED class, and only
0x31 has a bound driver (the other three sit at `waiting_for_supplier`). No `frame`, no
`led_current`, no `boot_animation`.

So on this unit the ring is reachable only through the LED co-processor, and no published work
takes that route from a non-stock system. That leaves the SCP protocol - the work this document
maps out above - as the only open path.

## Android's own transport, found (2026-12-05)

The Android LED stack does not use `/dev/aipc` on this unit. `libacehal_amf.so` is the one library
that mentions `tinysys`, and its symbols say it plainly:

```
amf_tinysys_intf_open / _sendto / _recvfrom / _ioctl / _close
tinysys_dpk_threadReadInit          ("tinysys IPC read loop already running")
/dev/tinysys_ipc_2                  <- the path it opens
```

So FireOS's chain is `ledcontroller -> libace_ledmgr (mpcAmf) -> libacehal_amf -> /dev/tinysys_ipc_2`,
which is exactly the MPC consumer this document identified. The `/dev/aipc` string in
`libace_aipc.so` belongs to another platform's path.

`mpcAmf_init` (libace_ledmgr.so 0x50fc) builds two 32-bit ids for its channel:
**0xC0A10001 and 0xC0A10002**, gets the header size from `aceAmf_getMsgSendHdrSize` and calls
`aceAmf_init`. `amf_encode_hdr` (libamf.so 0x6e08) writes a **21-byte** header, packed: a protocol
byte at 0, `u32` at 1, `u32` at 5, `u16` at 9, `u16` at 0xb, `u32` at 0xd, `u8` at 0x11 (a second
branch writes `u8` at 0xf, `u32` at 0x10 and `u8` at 0x14). `amf_decode_protocol` accepts protocol
values below 0x10.

Tried with that knowledge: 34 messages of `[21-byte header][20-byte command]` with
`id = 0x0D` (stopAllAnimations), protocol byte 0..0x10 and both orders of the two ids, all fields we
could not derive left zero. **No visible change on the ring.** So the header carries more than the
ids - the remaining fields come from the channel/endpoint databases at init, which is the next thing
to decode.

Also checked: the four `brhgptlk_0..3` MTD partitions (256 KiB each, identical, starting `NANDCFG!`)
are NAND configuration blocks, not LED firmware - the ring's manager really is in the SCP image.

### The header fields come from the channel database (2026-12-05)

`amf_encode_hdr` (libamf.so 0x6e08) fills the message header out of a database pointer `r2` and a
second structure `r5`:

| header offset | source | notes |
|---|---|---|
| 0 | protocol | `0x0C` or `0x09` or `0x02` depending on the channel type |
| 1 (u32) | `[r2+0x8]` | endpoint/message id |
| 5 (u32) | `[r2+0x10]` | |
| 9 (u16) | `[r2+0xc]` | |
| 0xb (u16) | `[r2+0x14]` | |
| 0xd (u32) | `[r5+0x4]` | sequence counter |
| 0x11 (u8) | 0 | |

So the two ids (0xC0A10001/0xC0A10002) are only part of it: the rest is database state created by
`aceAmf_init` -> `amf_create_channel_db`, and a per-send sequence number. Reconstructing those values
is the remaining work; guessing the header (34 variants) did nothing on the ring.

The kernel driver exposes debugfs counters at `/sys/kernel/debug/tinysys_ipc/`
(`tx_complete_timeouts`, `tx_buffer_wait_timeouts`, `unexpected_seqnum_errors`, `kfifo_*`), which
give a transport-level health check - after a 20-byte write to consumer 2 every counter stays at
zero, so the mailbox path itself is fine and the build is only about the payload.

Note: an `O_RDWR` open and a blocking read on the device can hang (the read side wants a specific
buffer shape); use `O_WRONLY | O_NONBLOCK` for probes.

## Inside the SCP: the validator and the LED handlers (2026-12-05)

With the image disassembled and the string references resolved, the firmware's own messages are
visible. The strings around the ring code, with their addresses:

| address | string |
|---|---|
| 0x26561 | `%s:Stop all anim failed: %d` |
| 0x2657d | `%s:Ledmgr::data_initConfig failed` |
| 0x2659f | `%s:Ledmgr::Error, beam_idx %hhu param out of range to num_leds %hhu` |
| 0x2662e | `data_getAnimationIndex` |
| 0x26677 | `frame_init_static` |
| 0x26689 | `setBrightnessMulti_mcuHal` |
| 0x266a3 | `mpcAmf_initializeMpcBuffer` |
| 0x266be | `mpcAmf_init` |
| 0x266ca | `%s:Invalid user-type: %d` |
| 0x2672e | `%s:Invalid amf protocol: %d` |
| 0x26765 | `setBrightness_is31fl3246` |
| 0x2677e | `getColor_is31fl3246` |
| 0x267ac | `legacy_handler` |
| 0x2680f | `Dispatcher %p on_msg: %p returned non zero status: %d` |
| 0x2685d | `%s:Invalid anim idx: %u` |

The code that uses them:

* **0x18752** logs `Invalid amf protocol: %d` after `lbu a5, 0x7(sp)` - the protocol byte it checks
  comes from **offset 7** of its parse buffer, not offset 0. Either the AP stack sends a prefix
  before the AMF header, or the SCP parses a different structure than `amf_encode_hdr` builds.
* **0xa58e** logs `Stop all anim failed` - the LED stop handler, so its caller is the command
  dispatcher reached from the ring consumer.
* **0x19be0** (`setBrightness_is31fl3246`) - the ring chip is an **ISSI IS31FL3246**, as on the
  older Echos, not the LP5036 the LED class suggests.
* **0x204fc** is the `legacy_handler` function.

## The dispatch, decoded (2026-12-05, second pass)

A second pass over the image traced the chain end to end and corrected the earlier lead.

**`0x1c700` is not AMF.** That code logs `queue.c` (`0x2d379`), and the constant `6` at `0x1c72e`
is a queue depth, not a header length: `lw a0,0x30(s0)` / `lw a0,0(a0)` / `li a1,6` / `sub a1,a1,a0`
computes the free-slot count passed to the queue post at `0x1b7f8`. A whole-image scan for
`li r,6` followed by a branch found six sites, none of them a header check.

**The header codec.** `amf_decode_hdr` (`0x17984`) accepts a header of **24 or 23 bytes**
(`0x179a0: li a0,0x18; bne a5,a0`, then `0x179aa: li a0,0x17; bne a5,a0`); anything else logs
`"%s:amf_hdr_size invalid, size(%d)"` (`0x286b1`) and fails with `-0x24`. `amf_decode_protocol`
(`0x1793a`) reads the protocol byte at **offset 0** (`lbu a1,0x0(a2)`) and rejects values `>= 0x10`.

`amf_encode_hdr` (`0x177be`) writes the header, and the point the earlier probes missed is that
**every multi-byte field is big-endian**: stores go through `0xb2bc`, and `0xb29c` rebuilds a
32-bit value from four `lbu` plus shifts.

Layout of the 21-byte variant (`0x178aa`), the one matching the AP-side reconstruction:

| offset | size | field |
|---|---|---|
| 0x00 | u8 | protocol (`0x08`, `0x0c` or `0x02`, per channel type) |
| 0x01 | u32 BE | id1 |
| 0x05 | u32 BE | id2 |
| 0x09 | u16 BE | `[db+0xc]` |
| 0x0b | u16 BE | `[db+0x14]` |
| 0x0d | u16 BE | 4th argument |
| 0x0f | u8 | flag |
| 0x10 | u32 BE | `[db+4]` |
| 0x14 | u8 | 0 |

The 24-byte variant (`0x177be`) writes `u32 @0x0f`, `u8 @0x13 = 0` and `u16 @0x16`, i.e. exactly
the size `amf_decode_hdr` accepts.

**The dispatch.** `amf_process_msg` (`0x17d56`) → `amf_process_msg_chnl_data_req` (`0x18642`) →
endpoint callback → `mpcAmf_callback` (`0x15004`) → `mpcService_getAndProcessSectionData`
(`0xa2xx`..`0xaef0`) → the `switch (section_code)` at `0xa61c`. The code is the **big-endian u32 at
`section+4`** (`0xa55c: addi a0,s3,4`, `0xa560: jal 0xb29c`). There is no static `(id, handler)`
table in the image; the only computed `jalr` dispatch is the three-slot registered-callback loop at
`0x15056`.

**The switch.** `0xa61c: li a0,0x10; bge a0,a5,0xa734` sends every code `<= 0x10` into a
second-level compare tree; `0x11`, `0x12` and `0x13` have explicit, decodable compares
(`0xa624` → `0xa8c8`, `0xa62a` → `0xa904`, `0xa630` falls into `0xa634`); everything else reaches
`0xab56`, which logs `"%s:Unexpected section_code, %d"` (`0x2a2a4`).

`aceLedMgr_stopAllAnimations` is `0xc76c` (it logs with `0x2bc87`), and exactly one case calls it:
`0xa580: jal 0xc76c`, whose error path logs `"Stop all anim failed"` (`0x26561`). So the command id
is one of `0x00..0x10`. `0x0D` remains the best candidate, from the AP side
(`mpcClient_stopAllAnimations: movs r0,#0x0d`), but it is **not provable from the image**: the
compare immediates sit in 4-byte words that `llvm-mc` renders as `<unknown>` (opcode `0x67` with
`funct3 != 0`, reserved as JALR yet behaving like a branch).

Case to handler, where it is pinned down:

| case | handler |
|---|---|
| `0xa580` | `aceLedMgr_stopAllAnimations` (`0xc76c`) |
| `0xa5fa` | `aceLedMgr_setBrightness` (`0xc27c`) |
| `0xa712` | `aceLedMgr_startAnimation` (`0xbf32`) |
| `0xa7f2` | `aceLedMgr_setBeamHeading` (`0xc4ec`) |
| `0xaa58` | `aceLedMgr_startAnimationWithConfig` (`0xbc3a`) |
| `0xa8ce` / `0xa91c` | `stopAnimation` / `getActiveAnimations`, codes `0x11` / `0x12` |
| `0xab26` | `aceLedMgr_init` (`0xb5e2`) |

Next experiments, cheapest first: (1) re-send with protocol `0x08` and big-endian fields, since
every earlier probe was little-endian; (2) probe the section signature the parser checks before the
switch (`"%s:Invalid section signature: %d"`, `0xa4e2`); (3) walk the 17 candidate codes
`0x00..0x10`, starting at `0x0D`, one write at a time and watching
`/sys/kernel/debug/tinysys_ipc/`; (4) as a last resort, capture a real `ledcontroller` write from a
rooted stock image and replay it byte for byte.

### What was tried against the live ring (2026-12-05)

**The transport is not the problem.** `tinysys_ipc_write` copies the user buffer unchanged, takes
the consumer index from the device minor, and waits for an SCP completion — a failure would bump
`tx_complete_timeouts` and return `-ETIMEDOUT`. Every write below returned the full byte count and
left that counter at zero, so the SCP acknowledges each buffer; the drop happens above the IPC
layer.

None of these changed the ring:

| frame | result |
|---|---|
| 21-byte header, protocols `0x00..0x10`, both id orders, body `{0, 0x0D, …}` (34 messages) | no change |
| 24-byte header, proto `0x08`, ids `C0A10001`/`C0A10002`, body `{0, 0x0D}` | no change |
| same, body `{1, 0x0D}` — the value the AP builder actually writes | no change |
| same, sequence field `0` and `4`, length field `20` and `0` | no change |
| AP-shaped: src `C0A10002`, dst `C0A10001`, ports `0x1001` in both header fields, `hdr[0x16]=20` | no change |
| the same frame with the two nodes swapped | no change |

Two consequences. `amf_decode_hdr` accepting the length proves only that the IPC layer took the
buffer; the drop is in `amf_process_msg_chnl_data_req` (0x18642) or the endpoint lookup at
`0x1737a`.

## The instruction-set anomaly, decoded (2026-12-05, third pass)

The words LLVM renders as `<unknown>` are neither data nor a reserved `jalr`: they are a **fused
compare-and-branch**, 32 bits, opcode `0x67`, with the condition in `funct3`:

```
imm[12] | imm[10:5] | imm5 | rs1 | cond | imm[4:1] | imm[11] | 0x67
```

The branch offset uses the standard B-type scramble — which is why forcing opcode `0x63` lands on
the right target — `rs1` is the tested register, and the `rs2` slot carries a **sign-extended 5-bit
immediate** (−16..15). `cond` is 1 BEQ, 2 BNE, 3 BLT, 4 BGE. This is Andes AndeStar V5's
"compare with a small constant and branch" extension; 1504 words match, 1215 of them in `.text`.

With `imm = rs2` the section switch at `0xa61c` decodes to a clean partition:

| code | handler |
|---|---|
| 0x05 | `aceLedMgr_startAnimation` (0xbf32) |
| 0x08 | `aceLedMgr_setBrightness` (0xc27c) |
| 0x09 | `aceLedMgr_getBrightness` (0xc38a) |
| 0x0a | `aceLedMgr_getNumLeds` (0xc484) |
| 0x0d | `aceLedMgr_stopAllAnimations` (0xc76c), reached from 0xa580 |
| 0x11 / 0x12 / 0x13 | `stopAnimation` / `getActiveAnimations` / `getLedState` |

**Byte order, corrected.** `0xb29c` and `0xb2bc` are **little-endian**, not big: `load32(section)`
must equal `0x5244484D` for the bytes `4D 48 44 52` ("MHDR") and `load32(chunk)` must equal
`0x47495353` for "SSIG". The AP's little-endian layout is right; the earlier "write BE" advice in
this document was wrong.

**The full message is 68 bytes**: a 24-byte AMF header, a 12-byte `MHDR` section (signature, the
constant `0xBABA0001` at +4 that is never compared, and the **chunk count** at +8, which must be 1 —
the SCP loops `for (i = 0; i < count; i++)`, so a zero count means the frame is accepted and
silently dropped), a 12-byte `SSIG` chunk (tag, id 0, length 0x20), then the 20-byte payload
`{1, code, counter, args}`.

**Still not landing.** With exactly that frame — `0x0d`, `0x08` (setBrightness) and the getter
`0x0a` — the ring does not change, and no reply can be observed: `read()` on the nodes fails with
`EINVAL` on 0 and 2 and `EPERM` on 1. Every variant tried (both node orders, big- and
little-endian header fields, chunk count 0 and 1) leaves the SCP on its boot animation.

## Turning the ring off without the SCP

A working result that does not depend on the protocol: unbinding the driver releases the AP-side
`led_power` regulator, and the ring stays dark.

```
echo 0-0031 > /sys/bus/i2c/drivers/lp50xx/unbind     # off  (led_power: disabled)
echo 0-0031 > /sys/bus/i2c/drivers/lp50xx/bind       # back on
```

The regulator's `state` attribute is read-only, so there is no "powered but driverless" mode:
either the driver holds the rail and the SCP repaints, or the rail is off. Writing over the
animation is a rate lottery — `red`/`green`/`blue`/`brightness` reaches about 23 Hz per LED, the
single-write `color` attribute about 51 Hz, and the SCP repaints at about 51 Hz.

## The stock capture attempt (2026-12-05)

Goal: take a byte-exact reference frame from Amazon's own `ledcontroller`, so that the SCP channel
no longer has to be guessed.

Prepared: the stock system image (`ota/stock/system.img`) repacked with `ro.debuggable=1`,
`ro.adb.secure=0` and `persist.sys.usb.config=adb` (116 MB, `-no-xattrs`), flashed into slot B
together with Amazon's boot (`boot-amazon.img`). Slot B is the unverified slot, so the bootloader
could try it without touching slot A.

Result: the unit never reached Android. After `select-b` and a reboot it came up as the MediaTek
download gadget (`1949:0660`) with no adb device and no network, i.e. it fell back to the preloader.
Recovery took the known path — upload `access.img` during the preloader window, flash
`boot-alpine.img` and `rootfs.squashfs` into `boot_b`/`system_b`, `select-b`, reboot — and the board
came back on Alpine (stock kernel, `wlan0`, `btbridge`, `lp50xx` bound).

So stock-from-slot-B is a dead end as tried. Anything further has to go through slot A:
`uboot_a_noverify.img` to skip verification, the modified image in `system_a`, and a way to select
slot A (`select-a.img` exists in the bundle). That is a larger and riskier change and was not
attempted.

Useful by-products of the attempt: `access.img` plus `bl2.listen` gets fastboot on demand from any
power state, and the Home Assistant socket (`switch.smart_plug_socket`) can power the unit, so
power cycles no longer need a human.

## Slot A, and the end of the stock route (2026-12-05)

Second attempt, this time on slot A with verification bypassed: `uboot_a_noverify.img`, Amazon's
stock boot and the adb-enabled system. The kernel started and died silently right after `el3_exit`;
U-Boot's own log showed `Loading <NULL> from 0x0` and `Booting using the fdt blob at 0x000000`, so
the patched U-Boot was handing the kernel a broken FDT.

Restoring the original `uboot_a.img` changed the picture: U-Boot then loaded the ramdisk, the kernel
started and the unit booted **stock Fire OS** — the ring switched to Amazon's own animation, which
means `ledcontroller` was live and talking to the SCP. But the stock system is a `user` build with
adb disabled: no USB gadget enumerated, `adb devices` stayed empty, and there is no network to reach
it. Without a shell there is nothing to observe.

Our repacked system did not boot under the patched U-Boot either.

So the reference-frame route needs a patched U-Boot with a correct FDT handoff — the separate
`cannoli-uboot-bypass` project — not merely a modified system image. Until that exists, the ring
stays at "off works, control does not".

The unit was restored: original `uboot_a`/`uboot_b`, stock `system_a`, `boot-alpine.img` and
`rootfs.squashfs` in `boot_b`/`system_b`, `select-b`, reboot. It came back on Alpine with the stock
kernel, `wlan0` addressed, `btbridge` running and `lp50xx` bound.

## The color attribute, measured (2026-12-05)

The ring's LED class attribute takes **`R G B` in decimal**, not a hex string:

```
before: "0 0 226"     # what the SCP paints
after:  "218 0 0"     # our "255 0 0" reached the chip
later:  "0 0 226"     # 300 ms on, the SCP repaints
```

So a write with `FF0000` (the earlier attempt) was malformed, and even a correct one is overwritten
within a third of a second. TECHO5 drives the Dot 5 ring through exactly this attribute
(`ClassRingDir` in `echod/internal/hardware/led/led.go`), so their path is the same one.

Their cannoli install also upgrades **TEE, SCP and MCUPM from the 8349 OTA**, and their slot-B ring is
reported working. That suggests the SCP build decides whether the boot animation starts on its own:
ours does, and the script image on this laptop is a FIT carrying the very firmware we disassembled
(payload at 0xC4, identical to `scp-fw.bin`), so reflashing it would change nothing. Testing the
hypothesis needs 8349's `scp.img`, which is not on disk and would have to come out of the OTA.

## The ring was never the SCP (2026-12-05, the answer)

The animation that repainted every write is a **kernel LED trigger**, not the co-processor:

```
$ cat /sys/class/leds/lp5036:ledmod_0/trigger
none kbd-scrolllock ... timer [boot-anim]
```

`boot-anim` is a vendor trigger that arrives through the device tree (`linux,default-trigger` in the
`lp5036` nodes). U-Boot has a function called `disable_boot_animation` that deletes exactly that
property before starting Linux - which is why a slot-B boot on the TECHO5 image leaves the ring free,
and why ours did not: the property was still there and the trigger kept repainting at its own rate.

Take the trigger off and the ring is ours:

```
for i in $(seq 0 11); do echo none > /sys/class/leds/lp5036:ledmod_$i/trigger; done
echo 255       > /sys/class/leds/lp5036:ledmod_3/brightness
echo "0 255 0" > /sys/class/leds/lp5036:ledmod_3/color
```

Verified on the unit: a red ring held its colour indefinitely, and a single segment could be lit
green while the rest stayed dark. The colour attribute takes `R G B` decimal; the driver clamps 255
to 218.

So the whole AMF/MPC trail in this document, while accurate as a description of Amazon's own stack,
was **not** what stood in the way of driving the ring from Linux. FireOS may well use the SCP for
its animations; a plain Linux boot does not need it at all.

## Playing Amazon's own animations (2026-12-05)

The stock system carries the original Alexa ring animations in
`/system/etc/led-resources/*.animation_bin` - 115 of them (`volume_step-*`, `ca-active-start_step-*`,
`call_incoming`, `OTA_B_4`, `anim_start_phase2`, ...). The format is plain:

```
"animagictotl" + u32 frame count          (big-endian)
repeated:
  "fram" + u32 duration_ms + 36 bytes     12 segments x RGB
  "loop"                                  loop point, no payload
```

`tools/animagic.py` replays a file on the ring through `/sys/class/leds/lp5036:ledmod_N/color`, and
the image now ships:

* `/usr/local/bin/animagic.py` and `/usr/local/bin/ringplay` (with `/usr/bin` symlinks),
* `/usr/share/led-resources/` with all 115 animations,
* `/etc/ring-off.sh`, run from `inittab`, which drops the `boot-anim` trigger on every boot.

```
ringplay list                  # all animation names
ringplay volume_step-10        # the numeric prefix may be omitted
ringplay 107.anim_start_phase2 --once
```

Verified on the unit: the boot animation replays frame for frame, `volume_step-10` plays its two
frames with the loop point honoured, and the ring stays quiet afterwards.

### Colour profiles

The animation files are plain RGB, so any palette is a recolour rather than new content. The player
rotates the hue of every pixel in HSV, which keeps the animation's shape and brightness intact and
leaves white white (it has no saturation to rotate):

| profile | hue shift | stock blue/white becomes |
|---|---|---|
| `stock` | 0 | blue / white |
| `red` | +130 | red / pink |
| `green` | +240 | green / yellow-green |
| `yellow` | +180 | yellow / orange |
| `purple` | +60 | purple |
| `cyan` | -60 | cyan |

```
ringplay volume_step-10 --profile green
ringplay call_incoming --profile red --once
ringplay 107.anim_start_phase2 --set 255 120 0     # one flat colour, brightness kept
ringplay volume_step-10 --hue 90 --sat 0.7 --gain 0.8
```

Measured on the unit: `--hue 130` turns the stock blue into red/pink, `--hue 240` into
green/yellow-green, and the boot animation stays frame-accurate under either.

## Playback: TECHO5's led package, one player at a time

The ring is driven by `animtool` (`tools/animtool/main.go`), a small Go program built against
TECHO5's `internal/hardware/led` package. It plays a stock `.animation_bin` through `Ring.SetFrame`,
which is the write path that has been in production on their units.

Two of their decisions matter, and both were measured here:

* **brightness is written once** to `max_brightness`; the chip scales the colours by it. Writing it
  per frame doubles the I2C traffic for nothing.
* **only changed segments are written** per frame (`setClass` compares against the last frame).

What actually made the ring stutter, though, was not the write path at all: processes accumulated.
Twelve players and daemons ended up painting the same twelve segments in turn. Three rules now
prevent that:

* `animtool` takes `flock` on `/tmp/ring.lock` and exits with code 3 when another player holds it;
* `ringplay` stops the current player and waits until it is really gone before starting the next;
* `btplay.sh` takes the same kind of lock (`/tmp/btplay.lock`), because two pipelines on one
  bluealsa PCM starve each other and the stall watchdog then restarts both forever.

Build, inside a checkout of TECHO5's module (the led package is `internal`, and the CLI's
cobra/viper dependencies are avoided entirely):

```
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -tags dot,cannoli -o animtool ./cmd/animtool
```

`scripts/ringd.py` binds the ring to the unit's own inputs: `event3` keys 114/115 are volume
down/up, `event1` EV_SW code 14 is the mute switch, `event2` key 113 is the mute button. Mute paints
the ring solid red, a volume step plays `volume_step-NN` once and blanks the ring. One-shot playback
is `--once`: the stock files that carry a `loop` marker between frames would otherwise loop forever.

## The ring answers the voice

`tapd.py` already reads the microphone array for tap detection, so the same stream drives the
ring: a blue bar that fills with the voice and fades when you stop. The levels were measured on the
unit rather than guessed - the noise floor sits at rms ~12, quiet speech around 200-400, loud speech
up to ~2500 - so the gate is 60 and the top of the scale is 900, with a `** 0.6` curve so ordinary
speech is visible instead of only shouting.

It is off unless `TAP_VU=1`, which `/etc/tapd.conf` sets, and `tap-start.sh` exports. It stays quiet
while `animtool` is painting the ring and while the unit is muted, so it never fights another player.

## How TECHO5 does the microphone array

Their cannoli support documents the differences plainly (`echod/internal/hardware/mic/device_cannoli.go`):

* the capture is **card 0, device 9** — six channels at 96 kHz: the first three are the
  microphones, the last two are a reference of what the speaker plays, used for echo
  cancellation;
* on that path the stream runs at the rate it is asked for, unlike `hw:0,8` here, which
  delivers faster than 48 kHz;
* they run a **superdirective beamformer** (`steered_mix.go`, ~213 lines over their own
  `array` helper): one beam per ring segment, pointed where speech last came from, with a
  null on the speaker while it plays, and a canceller behind it driven by the reference;
* measured on their wake bench: the beam caught 79 of 114 prompts against 60 for a single
  microphone when music was playing.

That last number is the whole answer to "why is stock better from across the room". The
reason we cannot simply take it: `hw:0,9` yields silence on this port (a 12 s capture came
back as all zeros) because the AFE route, the filters and the reference channels that path
needs are part of their work, not a configuration. Switching to it means reproducing that
routing first.

What this port does instead: capture `hw:0,8`, adaptively pick the loudest of the three live
microphone channels (they are not in phase, so summing them cancels the voice), apply an AGC
before the model, and score the word on the device with microWakeWord's `alexa` v2 model.

## Beamforming across the UL9 microphones

`tools/beamtest/main.go` is the measuring stick for this: it reads a six-channel S32 capture,
estimates the delay between the microphones over the loudest window, forms a delay-and-sum
beam, and scores ch0 alone, the raw sum, and the aligned sum through the same model. The raw
sum is there to keep us honest — the channels are not in phase, and summing them was measured
to cancel the voice during this port, so it should score worst.

It is not wired into `micd` yet: the point is to know whether the beam earns its cost on this
array before it becomes a permanent part of the capture loop.

### The measurement says the beam is not needed here

Twelve seconds recorded on UL9 with the word spoken from across the room, scored three ways
through the model: the single channel, the delay-and-sum beam, and the raw sum.

```
estimated delays: ch1 vs ch0 = 0, ch2 vs ch0 = -1 samples at 24 kHz
ch0 alone   best 1.00, 23 hits
delay+sum   best 1.00, 23 hits
raw sum     best 1.00, 24 hits
```

All three are perfect, and the microphones are effectively coincident at this resolution, so
there is nothing for a beamformer to buy. The "it does not hear me from across the room"
complaint that motivated this work was the capture opened as S16 while parsed as S32 — the
model was being handed garbage on the device while the offline test looked fine. With the
format fixed, a single channel scores the word at 1.00 from the far end of the room.

Keep `tools/beamtest`: it is how that was settled, and it is what would show if a future
change to the capture made the channels disagree.

## What the model actually needs

Three numbers have to agree, and each of them was wrong at some point during this port:

* **rate** — the capture runs at 96 kHz; `micd` resamples it to 18 kHz for the model, which is
  what scored a recording of the word at 0.99 (16 kHz scored 0.87 and never crossed the cutoff);
* **chunk** — `ProcessAudio` must get 10 ms at that rate, so 180 samples. It was still being fed
  120, a leftover from a 12 kHz attempt, and that alone kept the device below the cutoff while the
  offline test looked perfect;
* **format** — `arecord` must ask for `S32_LE`; the parser keeps the top 16 bits, and opening the
  capture as S16 while parsing S32 fed the model noise.

With all three right the unit hears the word from the far end of the room, and `beamtest` shows
that the three microphones are coincident enough that a beam would add nothing.

## The listening turn, end to end

What happens now, in order, when the word is spoken over music:

1. `micd` scores the cancelled microphone stream; the model fires;
2. the stock intro plus a set of level frames paint the ring, and the chime plays;
3. **the music drops to a quarter of its level** and comes back when the turn ends;
4. speech keeps the window open and drives the level frames; three seconds of silence, or
   twelve seconds in total, end it;
5. the ring cascades out with `ca-active-end` and the music returns.

Mute (the privacy button) overrides all of it with a solid red ring until it is pressed again.

## What the stock ring actually does

The device's own configuration (`system/etc/uxconfig.json` inside the stock image) maps every
event to an animation, and two of them are **overlays** rather than whole-ring clips:

| Event | Animation | Frames | Note |
|---|---|---|---|
| `listening` | `ca-active-start` | 14 | cyan, opaque: the base ring |
| `thinking` | `active-thinking` | 6 | `transparent: true` - drawn over the base |
| `talking` | `active-talking` | 50 | `transparent: true` - drawn over the base |
| `speech-end` | `ca-active-end` | 15 | blue, the cascade out |
| `ntt-on` | `ntt-listening` | - | group 25, the notification ring |

That `transparent: true` is why the ring looks like several animations at once: the stock unit
layers thinking and talking on top of the listening clip, on separate groups. Our port paints one
thing at a time, so the same look means replaying those clips in sequence, not summing them.

The stock thinking clip is indigo (0,48,240), not violet, and talking is teal (0,252,179).
