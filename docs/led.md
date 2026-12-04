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
on the function that logs with it. The AMF code sits around `0x1c700` (it logs with the
`amf_decode_hdr` string) and the ring code is in the same image.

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

