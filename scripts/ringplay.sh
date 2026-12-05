Warning: Permanently added '192.168.88.238' (ED25519) to the list of known hosts.
#!/bin/sh
# Play a stock animation on the ring through animtool (TECHO5's led package).
#   ringplay NAME|PATH [--profile P] [--once]
# The stock files carry a numeric prefix (31.volume_step-17.animation_bin), so a bare
# name is resolved through a glob. Extra arguments go through to animtool.
ANIM="$1"
[ -z "$ANIM" ] && exit 2
shift

f=""
[ -f "$ANIM" ] && f="$ANIM"
[ -z "$f" ] && [ -f "/usr/share/led-resources/$ANIM" ] && f="/usr/share/led-resources/$ANIM"
[ -z "$f" ] && f=$(ls /usr/share/led-resources/*"$ANIM"*.animation_bin 2>/dev/null | head -1)
[ -z "$f" ] && { echo "ringplay: no such animation: $ANIM" >&2; exit 1; }

players() {
	n=0
	for d in /proc/[0-9]*; do
		c=$(cat "$d/cmdline" 2>/dev/null | tr '\0' ' ')
		case "$c" in *"/animtool "*) n=$((n+1)) ;; esac
	done
	echo "$n"
}

# Stop the current player and wait for it: starting the next one before the old one has
# exited made pressed-in-a-row volume keys race and left the ring on a stale frame.
for d in /proc/[0-9]*; do
	c=$(cat "$d/cmdline" 2>/dev/null | tr '\0' ' ')
	case "$c" in *"/animtool "*) kill "${d#/proc/}" 2>/dev/null ;; esac
done

i=0
while [ "$(players)" -gt 0 ] && [ $i -lt 20 ]; do
	sleep 0.1 2>/dev/null || sleep 1
	i=$((i+1))
done

exec /usr/local/bin/animtool "$f" "$@"