Alpine Linux on the Amazon Echo Dot 5 (cannoli, MediaTek MT8519BAAV), running on the **stock signed
kernel** `5.4.86-ab0013323246848`. Nothing outside slot B is modified.

These are the notes for **v0.2**.

## Working

- **Speaker output** — AFE/DPCM fix (`O04 I40 Switch`), `pcm.speaker` 48 kHz plug, speaker digital
  volume baked at −12 dB (was 0 dB and far too loud).
- **Microphone array** — TLV320ADC5140 on `hw:0,8`: 4 channels at 48 kHz, channels 1–3 live.
  `/etc/mic-start.sh` binds the codec (it does not probe on a stock boot) and applies FireOS's
  `normal-capture builtin-mic-ti` mixer path.
- **Tap gestures** — `tapd.py` counts 1/2/3 acoustic taps (peak + rise + high-frequency ratio) and
  toggles the speaker mute; `/etc/tapd.conf` can run any command instead.
- **Wake word** — the mic stream feeds openWakeWord's `alexa` model on a host (`stream48.py` +
  `server/ww_server.py`), and a detection lights the ring and plays a chime. The capture arrives at
  **half speed**; the host corrects it by decimating by two and resampling 48k → 16k.
- **Bluetooth A2DP sink** — BlueZ 5.86 + bluealsad 5.0 built with `libfreeaptx` and `liblhdcv5`:
  SBC, AAC, aptX, aptX HD and LHDC-v5 **decode**. Measured: aptX HD 576 kbit/s decodes cleanly
  (11391 packets, 0 dropped); LHDC v5 decodes, though every phone we tried sends 400 kbit/s.
  The BT core is loaded as modules built against the stock kernel with all 267 symbol CRCs matching.
- **Bonds and the trusted flag survive reboots** — `/var/lib/bluetooth` lives on the writable
  `userdata` UBIFS volume.
- **SSH** — dropbear on :22, key-only, over Wi-Fi.
- **Temperature** — five NCP03 NTC channels via hwmon (`ncp03wf104`), plus a logging/threshold
  script.

## Not working / not started

- **LHDC v5 bitrate** — decoding works, but the **400 kbit/s ceiling is on the phone**: Android 17's
  `setCodecConfig` defaults to ABR 400k and ignores the sink's advertised maximum (we tried 900K and
  1000K). LineageOS behaves the same. The 400 ceiling is ABR's floor, not the link: aptX HD carries
  576 kbit/s with zero drops. See `docs/ldac.md`.
- **LDAC sink** — the phone negotiates LDAC and the transport goes active, but no media frames reach
  the host (0 bytes in the decoder); the block is below the audio stack. LDAC is deliberately not
  advertised, otherwise phones negotiate it and stall.
- **HFP calls** — the HF profile registers and the phone offers calls, but no SCO link appears; a SCO
  bridge (`arecord` PROFILE=sco ⇄ speaker, mics ⇄ SCO) plus AEC is still needed.
- **Follow-up loop** — with this image's `micd`, after an answer a new assist turn may be opened
  without speech (the chime repeats every ~10 s). Fixed in the sources after this build.
- **LED ring** — the SCP co-processor owns the twelve LEDs; Linux writes are repainted, the ring
  keeps the firmware animation.
- **Ultrasonic presence / tap-to-snooze** — implemented in the vendor DSP/NNA, needs reverse
  engineering.
- **Stereo pair** — Amazon's pairing is cloud-side; a Snapcast-based equivalent is planned.

## Install

Flash the asset to slot B (see `docs/flashing.md`):

```
mksquashfs rootfs rootfs.squashfs -comp gzip -b 131072 -all-root -noappend -no-xattrs
fastboot flash system_b rootfs.squashfs
fastboot reboot
```

On first boot the device brings up Wi-Fi, Bluetooth, SSH and the A2DP sink by itself. Put your SSH
public key into `/root/.ssh/authorized_keys` (the shipped image has the builder's key only) and set
your own Wi-Fi network in `/etc/wpa_supplicant.conf` before flashing.

`SHA256SUMS` covers `rootfs.squashfs`.