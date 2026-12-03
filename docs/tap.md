# Tap gestures without the accelerometer

A tap on the enclosure pauses music, dismisses a timer or ends a call. On the Echo Dot 5 Amazon
does this with **audio machine learning**, not with a discrete accelerometer driver — and on this
device the tape can be implemented the same way.

## What the stock firmware actually does

The stock FireOS system image (extracted from the 8349 OTA) contains:

```
system/bin/ace_sensorsd                     the sensor daemon
system/lib/libtap_detection_ml_pipeline.so  the tap detector
system/local/models/tapdetection            the model
system/etc/udss/camp-configs/TAP_AUDIO_Config.json   "Audio Tap pipeline"
system/etc/udss/camp-configs/ML_Tap_Config.json      streams Tap.TapPriorityCAMPStream,
                                                     Tap.TapMLEventLegacyCAMPStream
```

There is **no accelerometer anywhere** in that image — no `*accel*` file, no sensor HAL that reads
one, no device node, no config entry. Presence is done differently again: `WifiRadar_Config.json`
(Wi-Fi CSI) and the `USPD` (ultrasonic presence detection) streams.

The kernel agrees: `CONFIG_MTK_SENSOR_SUPPORT`, `CONFIG_NANOHUB` and every IIO accelerometer driver
are **not set**, the device tree has no accelerometer node, and a full I²C scan of all four buses
finds only the known chips (LED drivers, PMIC, MAX98396, TAS2764, TSL2540, TLV320ADC5140 and the
`amzn,cpld45575` CPLD). The CPLD's `EXT_INT` bit turned out to be a 1 Hz heartbeat, not motion.

## What this port does

`/usr/local/bin/tapd.py` (started by `/etc/tap-start.sh` from inittab) reads the 4-channel mic array
on `hw:0,8` and looks for a tap in 10 ms windows:

* peak amplitude above `TAP_PEAK` (default 6000; taps measure 8 000–32 000, the noise floor is a
  few hundred),
* a sharp rise over the running floor,
* a high-frequency ratio above 0.25 — the energy of the first difference over the total energy,
  which separates a broadband knock from harmonic speech and music.

A tap toggles the speaker mute (`amixer -c 0 cset numid=74 0` / `176`). Set `TAP_ACTION` in
`/etc/tapd.conf` to run any command instead, for example a Home Assistant webhook.

Measured on the unit:

```
tapd: tap peak=8713  hf=0.79 -> muted
tapd: tap peak=29899 hf=1.80 -> unmuted
tapd: tap peak=32768 hf=1.74 -> muted
```

## Why not the accelerometer

Amazon's marketing names an accelerometer, and the part may well be on the board, but it is not
wired to anything Linux can reach: the SCP (sensor co-processor, `scp@338000`, firmware in the
`scp` UBI volume) owns its own I²C bus, and the stock kernel has no sensor stack at all. Getting
raw data out would mean reversing the SCP firmware and its AP↔SCP protocol — a research project,
while the audio path is what Amazon itself ships and what already works here.
