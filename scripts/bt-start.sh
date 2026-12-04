#!/bin/sh
# Bluetooth bring-up for cannoli (Echo Dot 5, stock signed kernel).
#
# The stock kernel has CONFIG_BT off, so the BT core is loaded as modules built against that very
# kernel (CRCs checked). btmtksdio makes /dev/stpbt (raw H4), btbridge turns it into hci0 through
# /dev/vhci, and BlueZ + bluealsa sit on top.  See docs/bluetooth.md.

M=/lib/modules/techo5/bt
PHONE=${PHONE:-}          # phone BD address to trust/stream from, e.g. AA:BB:CC:DD:EE:FF

insmod /lib/modules/vendor/btmtksdio.ko 2>/dev/null
for m in ecc ecdh_generic bluetooth hci_vhci rfcomm; do insmod "$M/$m.ko" 2>/dev/null; done
sleep 1
[ -e /dev/vhci ] || mknod /dev/vhci c 10 137

setsid /usr/local/bin/btbridge >/tmp/btbridge.log 2>&1 </dev/null &
for i in $(seq 1 20); do [ -e /sys/class/bluetooth/hci0 ] && break; sleep 1; done

mountpoint -q /var || mount -t tmpfs tmpfs /var
mkdir -p /var/lib/bluealsa /var/run/bluealsa /tmp/dbus /var/lib/bluetooth
# bonds (and the "trusted" flag) survive a reboot: userdata is a writable UBIFS volume
mount -t ubifs /dev/ubi0_12 /var/lib/bluetooth 2>/dev/null

export DBUS_SYSTEM_BUS_ADDRESS=unix:path=/tmp/dbus/system_bus_socket
dbus-daemon --config-file=/etc/dbus-bt.conf --fork 2>/dev/null
sleep 1
setsid /usr/lib/bluetooth/bluetoothd -n -f /etc/bluetooth/main.conf >/tmp/btd.log 2>&1 </dev/null &
sleep 4

# LDAC is intentionally absent: without a working ldacBT-dec the phone negotiates LDAC and then
# stalls.  aptX HD is the best codec that actually plays here.
setsid /usr/bin/bluealsa -p a2dp-sink -c sbc -c aac -c aptx -c aptx-hd >/tmp/bluealsa.log 2>&1 </dev/null &
sleep 3

bluetoothctl power on >/dev/null 2>&1
bluetoothctl pairable on >/dev/null 2>&1
bluetoothctl discoverable on >/dev/null 2>&1
bluetoothctl discoverable-timeout 0 >/dev/null 2>&1
bluetoothctl system-alias "Echo-Dot-5" >/dev/null 2>&1
[ -n "$PHONE" ] && bluetoothctl trust "$PHONE" >/dev/null 2>&1
hciconfig hci0 class 0x240405 >/dev/null 2>&1

# a non-interactive agent, in case an untrusted device asks for authorization anyway
setsid sh -c 'while true; do echo y; sleep 0.3; done | bluetoothctl --agent NoInputNoOutput --timeout 86400' \
	>/tmp/agent.log 2>&1 </dev/null &

# btplay.sh finds the bonded phone itself unless PHONE is exported here
PHONE="$PHONE" setsid /usr/local/bin/btplay.sh >/tmp/btplay.log 2>&1 </dev/null &
