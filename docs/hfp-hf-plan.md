# HFP on cannoli: plan for our own hands-free unit

The investigation is in `docs/bluetooth.md`: the controller routes call audio to the PCM pins, not
over HCI, and it only codes mSBC onto those pins when the synchronous link is set up with the
**Enhanced** commands and a PCM data path. BlueALSA accepts the link with the legacy command, and
there is no way to pass it the parameters, so the PCM1 path carries noise (8 kHz) or near-silence
(16 kHz). This document is the plan for the alternative: a small hands-free unit of our own that
owns the link and bridges PCM1.

## What the reference does

`gamer92000/echo-dot-assist` (`docs/re-hfp.md`, `src/hassmic/hfp.c`, `scoaudio.c`) is the working
implementation on the same hardware. Its shell:

* SDP: Hands-Free 1.7, RFCOMM channel 1, wideband speech advertised while mSBC is used.
* AT: `BRSF`, `BAC=1,2`, `CIND`, `CMER`, `CLIP`, `CCWA`, `CMEE`, `NREC=0`; calls driven by `+CIEV`,
  `RING`, `+CLIP`; `ATA`, `AT+CHUP`, `AT+CHLD`, `AT+BCC` for "take the call here".
* Codec: `+BCS: 2` answered `AT+BCS=2` (mSBC), then the link is accepted with Android's mSBC T2
  parameters; the chip codes mSBC itself in both directions.
* Audio: the PCM devices at 16 kHz while the link is mSBC (8 kHz for CVSD).

## The kernel gap

The stock 5.4 kernel has only the legacy synchronous commands
(`hci_cp_setup_sync_conn`, `hci_cp_accept_sync_conn_req` in `include/net/bluetooth/hci.h`), no
`HCI_OP_ENHANCED_SETUP_SYNC_CONN` and no `BT_CODEC` socket option. So the kernel cannot express the
parameters the chip needs, and any SCO socket it accepts goes out as the legacy command.

Consequences:

1. The link must be accepted with a raw HCI socket (`AF_BLUETOOTH`, `SOCK_RAW`, `BTPROTO_HCI`),
   sending `Enhanced Accept Synchronous Connection` itself.
2. No SCO socket may be listening when the phone asks for the link, or the kernel answers first
   with the legacy command. That means we cannot keep BlueALSA's `hfp-hf` for the AT layer: we own
   the whole hands-free side.

## The commands (from Android's `esco_parameters.cc`, mSBC T2)

`Enhanced Accept Synchronous Connection`, opcode **0x043E** (BlueZ `monitor/bt.h`;
`Enhanced Setup` is **0x043D**), parameters in this order:

| field | value |
|---|---|
| bdaddr | the phone, 6 bytes big-endian |
| transmit_bandwidth / receive_bandwidth | 0x00001F40 (8000) |
| transmit_coding_format | 0x05 (MSBC), company 0x0000, vendor 0x0000 |
| receive_coding_format | 0x05 (MSBC), company 0x0000, vendor 0x0000 |
| transmit/receive_codec_frame_size | 60 |
| input_bandwidth / output_bandwidth | 0x00007D00 (32000) |
| input_coding_format | 0x04 (LINEAR), company 0, vendor 0 |
| output_coding_format | 0x04 (LINEAR), company 0, vendor 0 |
| input/output_coded_data_size | 16 |
| input/output_pcm_data_format | 0x02 (2's complement) |
| input/output_pcm_payload_msb_position | 0 |
| input_data_path / output_data_path | 1 (PCM) |
| input/output_transport_unit_size | 0x00 (0x10 also accepted on MT7663) |
| max_latency | 13 ms |
| packet_types | EV3 + NO_3_EV3 + NO_2_EV5 + NO_3_EV5 = 0x0388 |
| retransmission_effort | 0x02 (link quality) |

The PCM side then runs at 16 kHz, 16 bit, and the AFE's PCM1 path is the one already mapped:

* playback: `DL6` (`hw:0,3`) -> `O00 I00`, `O01 I01` -> PCM1
* capture: PCM1 -> `O02 I02`, `O03 I03` -> `UL5` (`hw:0,7`)

## Pieces and stages

1. **Profile registration.** Hands-Free record and an RFCOMM channel from BlueZ's
   `org.bluez.ProfileManager1`. No `dbus-python` on the image and no compiler on the board, so this
   is either a minimal D-Bus client in Python (the method call carries the RFCOMM socket as a
   passed file descriptor) or a small cross-built helper linked against `libdbus-1`.
2. **AT layer.** The commands above over the RFCOMM connection; log every line first, act later.
3. **Link.** On `+CIEV`/`RING`/`AT+BCS`, accept the phone's eSCO request with 0x043E and the
   parameters above; verify with `hcidump` that the link comes up with air mode 3.
4. **Audio bridge.** `arecord -D hw:0,7 -f S16_LE -c2 -r16000` -> speaker, and the microphone array
   -> `hw:0,3` at 16 kHz, with the tap detector stopped while a call is up.
5. **Acceptance.** A real call: caller audible in the speaker, caller hears the microphones, and
   `hcidump` shows one eSCO link per call with air mode 3.

## State of the prerequisites (2026-12-05)

* Python 3.14 on the board; `AF_BLUETOOTH`, `BTPROTO_RFCOMM` (3) and `BTPROTO_HCI` (1) all present.
* A raw HCI socket opens and binds successfully as root.
* `org.bluez.ProfileManager1` is on the bus.
* `dbus-python` is **not** installed; the rootfs is read-only, so it cannot be added at runtime.
* No compiler on the board; the laptop has the musl.cc armv7 cross toolchain used for the BT
  modules.
