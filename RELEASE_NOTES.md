Alpine Linux on the Amazon Echo Dot 5 (cannoli, MediaTek MT8519BAAV), running on the **stock signed
kernel** `5.4.86-ab0013323246848`. Nothing outside slot B is modified.

## Working

- **Speaker output** — AFE/DPCM fix (`O04 I40 Switch`), `pcm.speaker` 48 kHz plug, speaker digital
  volume baked at −12 dB (was 0 dB and far too loud).
- **Bluetooth A2DP sink** — BlueZ 5.86 + bluealsa 4.3.1: SBC, AAC, aptX, aptX HD. The BT core is
  loaded as modules built against the stock kernel with all 267 symbol CRCs matching.
- **Bonds and the trusted flag survive reboots** — `/var/lib/bluetooth` lives on the writable
  `userdata` UBIFS volume.
- **SSH** — dropbear on :22, key-only, over Wi-Fi.
- **Temperature** — five NCP03 NTC channels via hwmon (`ncp03wf104`), plus a logging/threshold
  script.

## Not working / not started

- **LDAC sink** — no usable open decoder: Alpine's `libldac` is encoder-only, the reverse-engineered
  decoder and Sony's own open-vela sources both register endpoints but deliver no PCM. aptX HD is
  the practical maximum. Not advertised on purpose, otherwise phones negotiate LDAC and stall.
- **Microphone capture** — the UL1 uplink route (AFE `Multi_In` + `tlv320adc5140`) still has to be
  worked out.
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
