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

The microphone ADCs are present and their drivers load, so `arecord` capture from the array is
the next thing to test; the DSP voice pipeline itself (wake word) is out of scope.
