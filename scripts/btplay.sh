#!/bin/sh
# Play whatever the phone streams over A2DP out of the speaker.
#
# bluealsa has no "stream started" event to hook, so the pipeline is simply retried; the bluealsa
# PCM only exists while a transport is open, so a failed open just means "not streaming yet".
#
# PHONE  - phone BD address, e.g. AA:BB:CC:DD:EE:FF
# RATES  - candidate rates; the plug in /etc/asound.conf resamples to 48 kHz for hw:0,1

PHONE=${PHONE:-}
RATES=${RATES:-"44100 48000 96000"}
[ -n "$PHONE" ] || { echo "PHONE is not set" >&2; exit 1; }
DEV="bluealsa:DEV=$PHONE,PROFILE=a2dp"

while true; do
	for R in $RATES; do
		arecord -D "$DEV" -f S16_LE -c2 -r "$R" -t raw 2>/dev/null \
			| aplay -q -D speaker -f S16_LE -c2 -r "$R" 2>/dev/null
	done
	sleep 1
done
