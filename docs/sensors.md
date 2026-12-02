# Sensors

## What is in the device tree

Temperature / thermal:

* `tmp108` (TI TMP108) nodes at `i2c@10019100` 0x4b and `i2c@11007000` 0x48/0x49/0x4a and
  `i2c@11008000` 0x48 — **but only on other SKUs**. On a retail Echo Dot 5 all of them fail to
  probe (`tmp108 3-0049: error reading config register: -6`, i.e. ENXIO / no ACK). The nodes are
  DT variants, not populated chips.
* `amazon,wifi_temp_sensor` — temperature of the Wi-Fi chip.
* `amazon,virtual_sensor` (cpu / skin / case / display / back) and `amazon,thermal_cooler` —
  the Android-style thermal framework.
* **Five NCP03WF104 NTC thermistors on the AUXADC** — these are the ones that actually exist.
  They are already exposed by the kernel as hwmon devices:

```
/sys/class/hwmon/hwmon0..4  name = ncp03wf104  temp1_input = millidegrees
```

Typical idle readings (device open, no cover): 29.8 / 40.4 / 24.6 / 37.1 / 38.1 °C.
`hwmon1` sits next to the TAS2764 amplifier (it follows playback volume), the coolest channel is
the best ambient candidate, but it reads low with the case open, so calibration must be done
assembled and in steady state. `scripts/tempmon.sh` logs all channels periodically and can run an
action above a threshold.

Light:

* `ams,tsl2540` (`tsl25403@39` on `i2c@11008000`) — ambient light sensor, driver `tsl2540` is in
  the kernel; not wired up to anything yet.

Other onboard I2C devices (useful context):

* `amzn,cpld45575` at `i2c@11008000` 0x08 — CPLD: LEDs/buttons/power sequencing.
* `ti,tas2764` 0x3e — speaker amplifier.
* `ti,tlv320adc5140` 0x4c and `akm,ak5704` 0x10 — microphone ADCs (4-channel array).
* LED drivers: `ti,lp5036`, `issi,is31fl3246`, `aw,aw21036` (alternative variants per SKU).
* `ti,ina231` (power monitor), `maxim,max98396`.

Input devices after boot: `mtk-kpd`, `gpio-privacy-state`, `gpio-privacy-button`, `gpio-keys`.

## Ultrasonic presence and tap-to-snooze

There is **no** ultrasonic sensor chip and **no** accelerometer in the device tree. On this
hardware those functions are done by the DSP/MCU side (tinysys, NNA — `amazon,nna-1.0`) and
reported to Android through the CPLD/DSP interfaces, so using them from Linux means reverse
engineering the CPLD registers or the DSP IPC — a separate project, not started yet.

## Microphones

The microphone ADCs are present and their drivers load, but AP-side capture does not work yet.
What was established:

* The mic array is on the **TI TLV320ADC5140** (`i2c@11008000` 0x4c, 4 channels; a second SKU uses
  the AK5704). Its mixer controls are in the card: `Ch1..Ch4 Gain / Slot Offset / Digital Capture
  Vol / DRE / Input Config A`.
* Signal chain (from `mendocino.c` / `mt8519-afe-pcm.c`): ADC -> `ETDM1_IN` (I2S input, the ADC is
  bit-clock master, `SND_SOC_DAIFMT_CBM_CFM`) -> AFE interconnect (`O26 I32`, `O27 I33`,
  `O28 I34` switches) -> memif `UL9`/`UL8`; a second route feeds `UL1` through the `Multi_In` mux
  (`UL1 Mux`, `Multi_In_Bck/Lrck/Sdata*` selectors).
* FireOS's own `system/vendor/etc/mixer_paths.xml` (mounted read-only from `system_a`) contains the
  exact capture path, `normal-capture builtin-mic-ti`:

  ```
  O26 I32 Switch=1, O27 I33 Switch=1, O28 I34 Switch=1, ADC Reset A=1,
  Ch1 Slot Offset A=1, Ch2=0, Ch3=2, Ch4=3,
  Ch1..Ch4 Gain A=14, Ch1..Ch3 Digital Capture Vol A=201, Ch4=0
  ```

* Applying that path makes `arecord -D hw:0,9 -f S16_LE -c4 -r48000` **run** (768 000 bytes per
  2 s, i.e. the DMA works) but every sample is **zero**: `ETDM1_IN` is never started
  (`dmesg` shows no `etdm1_startup`), so the ADC is not clocked and there is no data.
* `MT8519_XA_CAPTURE_Enable=1` (the vendor's hostless path) fails with
  `afe_hostless_pcm_open hostless pcm open fail err:-19`, and `HOSTLESS_VA` / `VA_Capture` open
  with `No such device` — those are the ADSP-side PCMs.

Conclusion: in FireOS the ADC is clocked by the **DSP** (the path above is the DSP's feed), and the
AP gets microphones through the ADSP PCMs (`ADSP_PCM_PLAYBACK`, `HOSTLESS_VA`, `VA_Capture`). The
AFE/card driver is built into the signed kernel, so the FE->BE start cannot be forced from
userspace. Capturing microphones therefore needs the tinysys/ADSP firmware loaded and the IPC
protocol spoken — a separate project.

