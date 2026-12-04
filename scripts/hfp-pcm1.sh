#!/bin/sh
# Route HFP call audio through the AFE's PCM1 port - the stock kernel's own HFP path.
#
# The MediaTek controller does not send SCO data over HCI; it puts the voice on its PCM
# interface, which the MT8519 AFE exposes as PCM1. See docs/bluetooth.md.
#
#   playback  DL6 (hw:0,3) -> I00/I01 -> O00/O01 -> PCM1 -> controller -> phone
#   capture   controller -> phone -> PCM1 -> I02/I03 -> O02/O03 -> UL5 (hw:0,7)
#
# Usage: hfp-pcm1.sh start|stop
#
# Requires bluetoothd without its own HFP and `bluealsa -p a2dp-sink -p hfp-hf`; the mixer path is
# only half the story - bluealsa still owns the HF session (AT layer) while the audio bypasses it.
#
# The tap detector holds hw:0,8 exclusively, so it is stopped for the duration of the bridge.

SW_PB1=85        # O00 I00 Switch
SW_PB2=86        # O01 I01 Switch
SW_CAP1=87       # O02 I02 Switch
SW_CAP2=88       # O03 I03 Switch
SW_LOOP=15       # PCM_Tx2Rx_Loopback_Switch, for testing only

DOWN=/tmp/hfp_down.sh
UP=/tmp/hfp_up.sh

stop() {
	for p in $(pgrep -f "$DOWN" 2>/dev/null) $(pgrep -f "$UP" 2>/dev/null) \
		 $(pgrep -x arecord 2>/dev/null) $(pgrep -x aplay 2>/dev/null); do
		kill -9 "$p" 2>/dev/null
	done
	sleep 1
	nohup /etc/tap-start.sh >>/tmp/tapd.log 2>&1 &
}

start() {
	stop

	for n in $SW_PB1 $SW_PB2 $SW_CAP1 $SW_CAP2; do
		amixer -c 0 cset numid=$n 1 >/dev/null 2>&1
	done
	amixer -c 0 cset numid=$SW_LOOP 0 >/dev/null 2>&1

	cat > "$DOWN" <<'EOF'
#!/bin/sh
while true; do
	arecord -D hw:0,7 -f S16_LE -c2 -r8000 -B 400000 -t raw 2>>/tmp/hfp_err.log \
		| aplay -q -D speaker -f S16_LE -c2 -r8000 -B 400000 -t raw 2>>/tmp/hfp_err.log
	sleep 1
done
EOF

	cat > "$UP" <<'EOF'
#!/bin/sh
while true; do
	arecord -D hw:0,8 -f S16_LE -c4 -r48000 -t raw 2>>/tmp/hfp_err.log \
		| aplay -q -D plughw:0,3 -f S16_LE -c2 -r8000 -t raw 2>>/tmp/hfp_err.log
	sleep 1
done
EOF

	chmod +x "$DOWN" "$UP"
	: > /tmp/hfp_err.log
	nohup "$DOWN" >/dev/null 2>&1 &
	nohup "$UP" >/dev/null 2>&1 &
	echo "hfp-pcm1: bridge running (down: UL5 -> speaker, up: mics -> DL6)"
}

case "$1" in
	start) start ;;
	stop) stop; echo "hfp-pcm1: stopped" ;;
	*) echo "usage: $0 start|stop" >&2; exit 1 ;;
esac
