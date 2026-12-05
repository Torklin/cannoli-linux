Warning: Permanently added '192.168.88.238' (ED25519) to the list of known hosts.
#!/bin/sh
# Tailscale on the board. Two things have to be handled first: the clock starts at
# 1970 (no RTC), which breaks TLS, and /var is tmpfs, so the node state lives on the
# persistent UBIFS volume that bt-start mounts at /var/lib/bluetooth.
#
# rdate/ntp do not get through this router (TCP/37 and UDP/123 are blocked), so the
# time comes from an HTTP Date header, which any web server hands out for free.

set_time() {
	h=$(wget -qS -O /dev/null "http://$1/" 2>&1 | sed -n 's/^  [Dd]ate: //p' | head -1)
	[ -n "$h" ] || return 1
	iso=$(echo "$h" | awk -F'[, ]+' '{
		split("Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec", m, " ");
		for (i = 1; i <= 12; i++) if (m[i] == $3) mm = i;
		if (!mm) exit 1;
		printf "%s-%02d-%02d %s", $4, mm, $2, $5;
	}')
	[ -n "$iso" ] || return 1
	date -u -s "$iso" >/dev/null 2>&1
}

mkdir -p /var/run/tailscale

i=0
while [ $i -lt 90 ]; do
	ping -c1 -W1 192.168.88.1 >/dev/null 2>&1 && break
	sleep 2
	i=$((i+1))
done

i=0
while [ "$(date +%Y)" -lt 2025 ] && [ $i -lt 12 ]; do
	for host in 192.168.88.1 time.google.com 1.1.1.1; do
		set_time "$host" && break 2
	done
	sleep 2
	i=$((i+1))
done

i=0
while [ $i -lt 60 ]; do
	mountpoint -q /var/lib/bluetooth && break
	sleep 1
	i=$((i+1))
done
mkdir -p /var/lib/bluetooth/tailscale

tailscaled --statedir=/var/lib/bluetooth/tailscale \
	--socket=/var/run/tailscale/tailscaled.sock >/tmp/tailscaled.log 2>&1 &

# The daemon alone stays in NoState: it has to be told to connect. With the node key
# already in the state directory this is silent; otherwise it prints a login URL to
# /tmp/tailscale-up.log.
i=0
while [ $i -lt 20 ]; do
	[ -S /var/run/tailscale/tailscaled.sock ] && break
	sleep 1
	i=$((i+1))
done
tailscale --socket=/var/run/tailscale/tailscaled.sock up --accept-dns=false \
	--netfilter-mode=off --hostname=cannoli >/tmp/tailscale-up.log 2>&1 &
