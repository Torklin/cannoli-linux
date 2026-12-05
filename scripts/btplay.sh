#!/bin/sh
# Play whatever the phone streams over A2DP out of the speaker. A2DP only: the HFP
# (handsfree/call) path was removed - it hijacked the AFE and left the amp muted after
# a call, and this port has no working call audio anyway.
#
# bluealsa has no "stream started" event to hook, so the pipeline is retried; the PCM
# only exists while a transport is open, so a failed open just means "not streaming yet".
# A stall watchdog restarts the pipeline when the transport is open but no ACL data
# arrives: that is what a call leaves behind.
#
# PHONE  - phone BD address. Optional: taken from BlueZ (first device object on the
#          adapter) so it follows whatever phone is paired. Pin it in /etc/btplay.conf
#          (PHONE=AA:BB:CC:DD:EE:FF) when several are paired.
# RATES  - candidate rates; the plug in /etc/asound.conf resamples to 48 kHz for hw:0,1

[ -f /etc/btplay.conf ] && . /etc/btplay.conf

RATES=${RATES:-"48000 44100 96000"}
LOG=/tmp/btplay.log

# One pipeline at a time. A second copy opens the same bluealsa PCM, starves the first,
# and both end up restarting forever - which sounds exactly like "the music died".
exec 9>/tmp/btplay.lock
flock -n 9 || { echo "$(date '+%F %T') already running, exiting" >> "$LOG"; exit 0; }
export DBUS_SYSTEM_BUS_ADDRESS=${DBUS_SYSTEM_BUS_ADDRESS:-unix:path=/tmp/dbus/system_bus_socket}

log() { echo "$(date '+%F %T') $*" >> "$LOG"; }

find_phone() {
	dbus-send --system --print-reply --dest=org.bluez / \
		org.freedesktop.DBus.ObjectManager.GetManagedObjects 2>/dev/null \
		| grep -oE 'dev_([0-9A-F]{2}_){5}[0-9A-F]{2}' \
		| head -1 \
		| sed 's/^dev_//; s/_/:/g'
}

acl_bytes() {
	hciconfig hci0 2>/dev/null | sed -n 's/.*acl:\([0-9]*\).*/\1/p' | head -1
}

pipeline() {
	arecord -D "$DEV" -f S16_LE -c2 -r "$1" -t raw 2>>"$LOG" \
		| aplay -q -D speaker -f S16_LE -c2 -r "$1" 2>>"$LOG"
}

log "start"
while [ -z "$PHONE" ]; do
	PHONE=$(find_phone)
	[ -z "$PHONE" ] && { log "no paired phone yet"; sleep 15; }
done
log "phone $PHONE"
DEV="bluealsa:DEV=$PHONE,PROFILE=a2dp"

while true; do
	for R in $RATES; do
		pipeline "$R" &
		pid=$!
		last=$(acl_bytes)
		stall=0
		while kill -0 "$pid" 2>/dev/null; do
			sleep 5
			now=$(acl_bytes)
			if [ "$now" = "$last" ]; then
				stall=$((stall + 1))
			else
				stall=0
				last=$now
			fi
			if [ "$stall" -ge 4 ]; then
				log "stalled at ${R}Hz (no ACL data 20s), restarting"
				pkill -f "arecord -D bluealsa" 2>/dev/null
				pkill -x aplay 2>/dev/null
				break
			fi
		done
		wait "$pid" 2>/dev/null
	done
	sleep 1
done