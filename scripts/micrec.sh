#!/bin/sh
# Record from the mic array: 4 channels, 48 kHz, 16 bit, in WAV.
# ch1..3 are the microphones, ch4 is unwired.
exec arecord -D hw:0,8 -f S16_LE -c4 -r48000 "$@"
