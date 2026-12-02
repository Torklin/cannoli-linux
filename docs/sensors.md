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

**Working.** Capture: `hw:0,8`, 4 channels, 48 kHz, `S16_LE`. Channels 1–3 are microphones, 4 is
unwired (matches TECHO5's note on the same array). Measured during a walk-up test: silence RMS
≈12, speech at 1–2 m RMS 50–200, close speech 600–3600 and full-scale peaks on the nearest channel.

What has to happen (baked into `scripts/mic-start.sh`):

1. **The converter is not bound after a stock boot.** The device tree node is fine and the card's
   `mediatek,etdm1-in-audio-codec` phandle points at it, but no driver is attached to `4-004c`, so
   the codec never registers and `ETDM1_IN` never starts — the capture stream runs and returns
   zeros. `echo 4-004c > /sys/bus/i2c/drivers/tlv320adc5140/bind` fixes it; `dmesg` then shows
   `tlv320adc5140-codec-a <-> ETDM1_IN mapping ok`. (`cannoli_hwfixup.ko` from TECHO5 is loaded
   first: it releases the ADC reset regulator and brings up the amp/ring.)
2. **FireOS's capture path** `normal-capture builtin-mic-ti` from
   `system/vendor/etc/mixer_paths.xml`, applied by numid because `amixer sset` by name trips over a
   broken control on this card:

   ```
   O26 I32 Switch=1, O27 I33 Switch=1, O28 I34 Switch=1, ADC Reset A=1,
   Ch1 Slot Offset A=1, Ch2=0, Ch3=2, Ch4=3,
   Ch1..Ch4 Gain A=30   (vendor: 14; the array is quiet, 30 dB is usable)
   Ch1..Ch3 Digital Capture Vol A=201, Ch4=0
   ```

Signal chain (from `mendocino.c` / `mt8519-afe-pcm.c`): TLV320ADC5140 (`i2c@11008000` 0x4c) ->
`ETDM1_IN` (I2S input, ADC is bit-clock master, `SND_SOC_DAIFMT_CBM_CFM`) -> AFE interconnect
(`O26 I32`, `O27 I33`, `O28 I34`) -> memif `UL8`. `UL9` opens but stays silent on this unit; `UL1`
via the `Multi_In` mux does not produce data either.

Echo reference: `O30 I40` / `O31 I41` put the DL2 playback on UL8's channels 4 and 5 (per TECHO5),
so echo cancellation can be built later.


