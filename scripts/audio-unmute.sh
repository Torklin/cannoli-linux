#!/bin/sh
# The TAS2764 has a hardware mute line, and it can latch (a Fire OS boot or a
# mute press leaves it asserted): the PCM runs, the amp powers up, and nothing is
# heard. Force Unmute overrides it, and it has to be re-applied every boot.
i=0
while [ $i -lt 60 ]; do
	[ -e /dev/snd/controlC0 ] && break
	sleep 0.5
	i=$((i+1))
done
i=0
while [ $i -lt 10 ]; do
	amixer -c 0 cset numid=76 1 >/dev/null 2>&1 && exit 0
	sleep 1
	i=$((i+1))
done
