#!/bin/sh
# Keep wlan0 associated and addressed.
#
# The MediaTek link drops on its own every 20-30 minutes, and on a read-only rootfs nothing
# notices: wpa_supplicant is not restarted, no DHCP client is left running, and the unit simply
# disappears from the network until it is rebooted. This watcher closes that hole:
#
#   * association lost        -> restart wpa_supplicant, then renew the lease
#   * associated, no address  -> renew the lease
#   * gateway unreachable     -> after two consecutive misses, re-associate
#   * wlan0 gone              -> re-run /etc/mt76-start.sh (driver + firmware handshake)
#   * power save stays off    -> the MT76 power save is what makes the link idle out
#
# Start it from inittab:  ::sysinit:/bin/sh -c '/usr/local/bin/wifi-watchdog.sh >/dev/null 2>&1 &'
#
# Note: udhcpc cannot rewrite /etc/resolv.conf on the read-only root, but that file is a symlink
# to /tmp/resolv.conf and the image ships working nameservers, so the failure is cosmetic.

IF=wlan0
LOG=/tmp/wifi-watchdog.log
CONF=/etc/wpa_supplicant.conf

log() { echo "$(date '+%F %T') $*" >> "$LOG"; }

assoc() { iw dev "$IF" link 2>/dev/null | grep -q '^Connected'; }
has_ip() { ip -4 addr show "$IF" 2>/dev/null | grep -q 'inet '; }

start_wpa() {
	log "starting wpa_supplicant"
	pkill -f "wpa_supplicant -B -i $IF" 2>/dev/null
	pkill -x wpa_supplicant 2>/dev/null
	sleep 2
	iw dev "$IF" set power_save off 2>/dev/null
	wpa_supplicant -B -i "$IF" -c "$CONF" >>"$LOG" 2>&1
	sleep 6
}

get_ip() {
	log "requesting a lease"
	udhcpc -i "$IF" -b -q -n -t 5 -T 3 >>"$LOG" 2>&1
	sleep 2
}

log "watchdog start (pid $$)"
fails=0
while true; do
	if ! ip link show "$IF" >/dev/null 2>&1; then
		log "no $IF - reloading the driver"
		/etc/mt76-start.sh >>"$LOG" 2>&1
		sleep 10
		continue
	fi

	iw dev "$IF" set power_save off 2>/dev/null

	if ! assoc; then
		log "not associated"
		start_wpa
		get_ip
		continue
	fi

	if ! has_ip; then
		log "associated but no address"
		get_ip
		continue
	fi

	gw=$(ip route 2>/dev/null | awk '/default/ {print $3; exit}')
	if [ -n "$gw" ]; then
		if ping -c1 -W2 "$gw" >/dev/null 2>&1; then
			fails=0
		else
			fails=$((fails + 1))
			log "gateway $gw unreachable (fail $fails)"
			if [ "$fails" -ge 2 ]; then
				log "re-associating"
				start_wpa
				get_ip
				fails=0
			fi
		fi
	fi
	sleep 10
done
