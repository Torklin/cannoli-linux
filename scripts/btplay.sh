#!/bin/sh
# Play whatever the phone streams over A2DP out of the speaker.
#
# bluealsa has no "stream started" event to hook, so the pipeline is simply retried; the bluealsa
# PCM only exists while a transport is open, so a failed open just means "not streaming yet".
#
# PHONE  - phone BD address to stream from. Optional: when unset, the one bonded device found under
#          /var/lib/bluetooth/<adapter>/<device> is used, which on this unit is the paired phone.
#          Set it in /etc/btplay.conf (PHONE=AA:BB:CC:DD:EE:FF) when more than one phone is bonded.
# RATES  - candidate rates; the plug in /etc/asound.conf resamples to 48 kHz for hw:0,1

[ -f /etc/btplay.conf ] && . /etc/btplay.conf

RATES=${RATES:-"44100 48000 96000"}

if [ -z "$PHONE" ]; then
	PHONE=$(ls -d /var/lib/bluetooth/*/*:*:*:*:*:*:* 2>/dev/null | head -1 | awk -F/ '{print $NF}')
fi

if [ -z "$PHONE" ]; then
	echo "btplay: no bonded phone yet; waiting"
	while [ -z "$PHONE" ]; do
		sleep 15
		PHONE=$(ls -d /var/lib/bluetooth/*/*:*:*:*:*:*:* 2>/dev/null | head -1 | awk -F/ '{print $NF}')
	done
fi
echo "btplay: streaming from $PHONE"

DEV="bluealsa:DEV=$PHONE,PROFILE=a2dp"

while true; do
	for R in $RATES; do
		arecord -D "$DEV" -f S16_LE -c2 -r "$R" -t raw 2>/dev/null \
			| aplay -q -D speaker -f S16_LE -c2 -r "$R" 2>/dev/null
	done
	sleep 1
done
