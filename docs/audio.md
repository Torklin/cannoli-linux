# Sound: making the TAS2764 speaker work

## Symptom

Playback to the speaker failed with:

```
DL2_FE: ASoC: no backend DAIs enabled for DL2_FE
```

## Cause

The AFE (audio front end) mixer control `O04 I40 Switch` (AFE_CONN4_1, bit 8) is an
auto-disabled connection: the DL2 backend is only reachable when that switch is on, and the
default state after boot is `0`.

`dpcm_fe_dai_prepare()` bails out with "no backend DAIs enabled" because
`is_connected_output_ep()` finds no connected path.

## Fix

Set `O04 I40 Switch` to `1` before opening the PCM:

```sh
# wait for the control device, then restore a minimal state file
alsactl -f /tmp/set_o04.state restore 0
```

`amixer` and `alsactl store` cannot be used on this card: one control
(`2,0,0,VA Beamforming,0`) is broken and makes the whole enumeration fail. Restoring a small
hand-written state file avoids touching it.

The state file contains just the needed control (`numid=... name='O04 I40 Switch'` with
`value.0`/`value.1` set to 1) and is applied by an init script that waits for
`/dev/snd/controlC0` first.

## Sample rate

`hw:0,1` accepts 48 kHz but **not** 44.1 kHz. A bluealsa/A2DP stream can be 44.1 kHz, so all
playback goes through an ALSA plug that forces the slave rate:

```
pcm.speaker {
	type plug
	slave {
		pcm "hw:0,1"
		format S16_LE
		channels 2
		rate 48000
	}
}
```

With `pcm.speaker` in `/etc/asound.conf`, `aplay -D speaker` accepts 44.1/48/96 kHz and resamples
to 48 kHz.
