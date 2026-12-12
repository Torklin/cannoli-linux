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

## Silent speaker with a working PCM: the amp's mute line

After a Fire OS boot, or after the mute button has been used, the TAS2764 can come up muted at the
hardware level. Everything then looks correct: `aplay -D speaker` succeeds, the AFE starts eTDM2,
the codec logs `tas2764_dac_event active` and `tas2764_trigger command: 1`, and nothing is heard.

The driver exposes `TAS2764 Force Unmute` (`numid=76`), which overrides the mute line:

```
amixer -c 0 cset numid=76 1
```

It is not sticky across a reboot, so `scripts/audio-unmute.sh` waits for `/dev/snd/controlC0` and
sets it from `inittab` on every boot. Verified on the unit: after a reboot the control reads
`values=1` and Bluetooth playback is audible.

## Форматы вывода: 32 бита и 96 кГц

Проверено на самом юните (`aplay -D hw:0,1`):

```
S16_LE -> работает
S24_LE -> Sample format non available   (упакованные 24 бита не поддерживаются)
S32_LE -> работает
96000 Гц + S32 -> работает
```

Поэтому `pcm.speaker_raw` в `asound.conf` просит **S32_LE**. Путь был прибит к S16,
и любой 24-битный кодек (aptX HD, LDAC) обрезался на входе — именно это имелось в виду
под «высокий битрейт обрежется нашим трактом».

Усилитель — **Maxim MAX98396** (моно). Его гейн — `numid=75` (0..20), и раньше он стоял
в нуле, а громкость делал цифровой аттенюатор кодека `numid=74` (0..201, где 201 = 0 дБ).
Цифровое ослабление на −10 дБ и давало «плоский» звук: `setVolume` теперь держит `74` на
201 и двигает `75`. `numid=68` — DRE (динамическое расширение), 0..15, стоит 11.

LDAC сознательно **не анонсируется**: см. [ldac.md](ldac.md) — кодек согласуется, транспорт
активен, но в декодер приходит 0 байт (проверено и на PipeWire, и на bluez-alsa; причина ниже
аудиостека — вероятно, пропускная способность HCI-моста). Если добавить `-c ldac` в запуск
bluealsa, телефон выберет LDAC и получит тишину. Рабочий максимум — **aptX HD**.
