#!/bin/sh
# Log the five NTC thermistors (hwmon*, name ncp03wf104) and fire an action above a threshold.
# See docs/sensors.md.
#
# THRESH - millidegrees Celsius
# ACTION - shell command run while the max channel is above THRESH
# LOG    - log file
# CHAN   - hwmon index to treat as "room" (informational only, the max is used for the threshold)

THRESH=${THRESH:-30000}
ACTION=${ACTION:-"echo hot"}
LOG=${LOG:-/tmp/temp.log}

while true; do
	line=""
	max=0
	for h in /sys/class/hwmon/hwmon*; do
		[ "$(cat "$h/name" 2>/dev/null)" = ncp03wf104 ] || continue
		t=$(cat "$h/temp1_input" 2>/dev/null)
		[ -n "$t" ] || continue
		line="$line ${h##*/}=$t"
		[ "$t" -gt "$max" ] 2>/dev/null && max=$t
	done
	echo "$(date +%s) max=$max$line" >> "$LOG"
	if [ "$max" -ge "$THRESH" ] 2>/dev/null; then
		echo "$(date +%s) HOT max=$max action: $ACTION" >> "$LOG"
		$ACTION >/dev/null 2>&1
	fi
	sleep 5
done
