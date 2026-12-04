#!/bin/sh
# Wake feedback: light the ring blue, play a short chime, then fade the ring.
led() {
	for d in /sys/class/leds/lp5036:ledmod_*; do
		echo "$1" > "$d/red"   2>/dev/null
		echo "$2" > "$d/green" 2>/dev/null
		echo "$3" > "$d/blue"  2>/dev/null
		echo 255 > "$d/brightness" 2>/dev/null
	done
}
led 0 80 255
aplay -D speaker /tmp/chime.wav >/dev/null 2>&1
sleep 0.2
led 0 20 90
sleep 0.4
led 0 0 0
