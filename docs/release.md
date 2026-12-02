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

## Release notes template

```markdown
Alpine Linux on the Amazon Echo Dot 5 (cannoli, MT8519BAAV), stock signed kernel 5.4.86-ab0013323246848.

Working:
- speaker output (AFE/DPCM fix, 48 kHz plug, −12 dB digital volume)
- Bluetooth A2DP sink: SBC / AAC / aptX / aptX HD (BlueZ 5.86 + bluealsa)
- bonds and the trusted flag survive reboots (userdata UBIFS)
- SSH (dropbear, key-only) over Wi-Fi
- temperature: five NTC channels via hwmon

Not working / not started:
- LDAC sink (no usable open decoder; see docs/bluetooth.md)
- microphone capture (the AFE uplink route still has to be found)
- ultrasonic presence and tap-to-snooze (vendor DSP/NNA, needs RE)

Asset: rootfs.squashfs — flash to slot B:
    fastboot flash system_b rootfs.squashfs
See docs/flashing.md.
```

## What must not be attached

* keys (`boardkey`, any `id_rsa`, `authorized_keys` of a real host),
* Amazon boot images, kernel modules built from Amazon's drops, `btbridge`,
* anything with a real SSID/PSK/BD address in it.
