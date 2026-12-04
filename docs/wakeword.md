# Wake word ("Alexa")

The Echo Dot 5 answers to "Alexa" again: the microphone array feeds openWakeWord's `alexa`
model, and a detection lights the ring blue and plays a short chime.

## The trap: the capture runs at half speed

The mic array's capture stream is **twice as slow as real time**. A 1 kHz tone played through
the speaker arrives in the capture as **498 Hz**, and speech sounds like a rumble. Measured
with `arecord -D hw:0,8 -f S16_LE -c 4 -r 48000 -d 6` while playing a 1 kHz tone.

That is why every wake-word attempt failed at first, even though the microphones clearly hear
taps and speech. The fix is two lines:

```python
y = resample_poly(x[::2], 1, 3)     # undo the half-speed capture, then 48k -> 16k
```

With that correction the same recording scores **1.000** on openWakeWord's `alexa` model; a
tone of 1 kHz comes back at 1000 Hz, and the duration is right.

Proof of the whole path: the word "Alexa" synthesised with `edge-tts`, played through the
speaker and re-recorded by the array, scores 1.000 on all three mic channels after the fix
(0.016 without it).

## The pipeline

```
board                                          host
arecord hw:0,8 48 kHz 4ch ──ch0──TCP 9999──▶  x[::2], resample 1/3 -> 16 kHz
                                               openWakeWord "alexa", AGC-free
                                               two frames over 0.5 -> detection
                                                   │
                                                   └─ ssh: /tmp/wake.sh → ring blue + chime
```

* `scripts/stream48.py` — on the board: capture and stream channel 0 at 48 kHz.
* `scripts/wake.sh` — on the board: light all twelve ring LEDs (`/sys/class/leds/lp5036:ledmod_*`),
  play `/tmp/chime.wav` through `pcm.speaker`, fade out.
* `server/ww_server.py` — on any host with `python3`, `openwakeword`, `onnxruntime` and `scipy`:
  receive, correct, detect, call back.

Measured on the unit:

```
peak=3214
*** ALEXA (score 0.90) ***
```

## Running it

Board (needs the mics up, see `docs/sensors.md`):

```
python3 stream48.py <host> 9999
```

Host:

```
pip install openwakeword onnxruntime scipy
python3 ww_server.py 9999
```

The ring feedback needs the host to reach the board over SSH (`~/.ssh/id_ed25519` or
`WW_KEY=/path/to/key`), which is how this port is administered anyway.

## Notes

* The bundled openWakeWord models include `alexa`, `hey_jarvis`, `hey_marvin`, `hey_mycroft`
  (`.../openwakeword/resources/models/*.onnx`); `ww_server.py` takes the model as an argument.
* A Russian pronunciation ("Алекса") works, but the English "э-ЛЕК-са" scores much higher.
* The ADC's analog gain matters: 30–42 dB (`Ch1..3 Gain A`) gives peaks of a few thousand for
  speech at conversational distance, which the model handles fine once the speed is corrected.
