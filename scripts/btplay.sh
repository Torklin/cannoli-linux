#!/bin/sh
# Play whatever the phone streams over A2DP out of the speaker.
#
# bluealsa has no "stream started" event to hook, so the pipeline is simply retried; the bluealsa
# PCM only exists while a transport is open, so a failed open just means "not streaming yet".
#
# PHONE  - phone BD address to stream from. Optional: when unset the address is taken from BlueZ
#          (the first device object registered on the adapter), so it follows whatever phone is
#          paired. Pin it in /etc/btplay.conf (PHONE=AA:BB:CC:DD:EE:FF) when several are paired.
# RATES  - candidate rates; the plug in /etc/asound.conf resamples to 48 kHz for hw:0,1

[ -f /etc/btplay.conf ] && . /etc/btplay.conf

RATES=${RATES:-"44100 48000 96000"}
export DBUS_SYSTEM_BUS_ADDRESS=${DBUS_SYSTEM_BUS_ADDRESS:-unix:path=/tmp/dbus/system_bus_socket}

find_phone() {
	# device objects look like /org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF
	dbus-send --system --print-reply --dest=org.bluez / \
		org.freedesktop.DBus.ObjectManager.GetManagedObjects 2>/dev/null \
		| grep -oE 'dev_([0-9A-F]{2}_){5}[0-9A-F]{2}' \
		| head -1 \
		| sed 's/^dev_//; s/_/:/g'
}

if [ -z "$PHONE" ]; then
	PHONE=$(find_phone)
fi

if [ -z "$PHONE" ]; then
	echo "btplay: no paired phone yet; waiting"
	while [ -z "$PHONE" ]; do
		sleep 15
		PHONE=$(find_phone)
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
