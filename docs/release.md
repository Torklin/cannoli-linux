# Publishing the image

The image is a build artifact, not source: it is ~87 MiB, it changes on every rebuild, and it is
derived from Alpine packages plus the files in this repository. It is published as a **GitHub
Release asset**, not committed:

* git refuses files over 100 MiB and every rebuild would add a new ~87 MiB blob to the history;
* releases allow 2 GiB per asset and keep the repository small;
* an asset comes with a version, notes and a checksum.

## Building

```sh
# with the assembled rootfs in ./rootfs
mksquashfs rootfs rootfs.squashfs -comp gzip -b 131072 -all-root -noappend -no-xattrs
sha256sum rootfs.squashfs > SHA256SUMS
```

`-no-xattrs` is mandatory (see `docs/flashing.md`).

## Creating the release

With `gh`:

```sh
gh release create v0.1 rootfs.squashfs SHA256SUMS \
	--title "v0.1 — first working build" \
	--notes-file RELEASE_NOTES.md
```

Or on the web: *Releases → Draft a new release → tag `v0.1`*, attach `rootfs.squashfs` and
`SHA256SUMS`, paste the notes.

`RELEASE_NOTES.md` is the `--notes-file`: it describes the build being published, so keep it in
step with the docs before tagging.

## Release notes template

```markdown
Alpine Linux on the Amazon Echo Dot 5 (cannoli, MT8519BAAV), stock signed kernel 5.4.86-ab0013323246848.

Working:
- speaker output (AFE/DPCM fix, 48 kHz plug, −12 dB digital volume)
- microphone array: 4 channels at 48 kHz on hw:0,8, channels 1–3 live
- tap gestures (acoustic, 1/2/3 taps) and the wake word "Alexa" via openWakeWord on a host
- Bluetooth A2DP sink: SBC / AAC / aptX / aptX HD (BlueZ 5.86 + bluealsa)
- bonds and the trusted flag survive reboots (userdata UBIFS)
- SSH (dropbear, key-only) over Wi-Fi
- temperature: five NTC channels via hwmon

Not working / not started:
- LED ring: owned by the SCP firmware, Linux writes are repainted (see docs/led.md)
- LDAC sink: negotiated, but no frames reach the host — the block is below the audio stack
  (see docs/ldac.md)
- HFP calls: the HF profile registers, but no SCO link appears
- ultrasonic presence and tap-to-snooze (vendor DSP/NNA, needs RE)

Asset: rootfs.squashfs — flash to slot B:
    fastboot flash system_b rootfs.squashfs
See docs/flashing.md.
```

## What must not be attached

* keys (`boardkey`, any `id_rsa`, `authorized_keys` of a real host),
* Amazon boot images, kernel modules built from Amazon's drops, `btbridge`,
* anything with a real SSID/PSK/BD address in it.
