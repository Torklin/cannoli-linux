#!/bin/sh
# Microphones (TLV320ADC5140 -> ETDM1_IN -> AFE -> UL8).
#
# On a stock-boot the converter's i2c device exists but no driver is bound to it: the card points
# its ETDM1_IN link at the node, yet the codec never probes, so the capture stream stays silent.
# Binding the driver by hand makes the card map tlv320adc5140-codec-a <-> ETDM1_IN; the rest is
# FireOS's own "normal-capture builtin-mic-ti" path from system/vendor/etc/mixer_paths.xml.
# Capture: hw:0,8, 4 channels, 48 kHz, S16_LE; ch1..3 are the mics, ch4 is unwired.
insmod /lib/modules/techo5/cannoli_hwfixup.ko 2>/dev/null
sleep 1
if [ -e /sys/bus/i2c/devices/4-004c ] && [ ! -e /sys/bus/i2c/devices/4-004c/driver ]; then
	echo 4-004c > /sys/bus/i2c/drivers/tlv320adc5140/bind 2>/dev/null
fi
[ -e /dev/snd/controlC0 ] || exit 0
amixer -c 0 contents 2>/dev/null | sed -n "s/^numid=\([0-9]*\),.*name='\(.*\)'/\1 \2/p" > /tmp/mic-ctls.txt
setb() {
	id=$(grep -F " $1" /tmp/mic-ctls.txt | head -1 | cut -d' ' -f1)
	[ -n "$id" ] && amixer -c 0 cset numid="$id" "$2" >/dev/null 2>&1
}
setb 'O26 I32 Switch' 1
setb 'O27 I33 Switch' 1
setb 'O28 I34 Switch' 1
setb 'ADC Reset A' 1
setb 'Ch1 Slot Offset A' 1
setb 'Ch2 Slot Offset A' 0
setb 'Ch3 Slot Offset A' 2
setb 'Ch4 Slot Offset A' 3
# vendor used 14 dB; the array is quiet, 30 dB is usable without clipping at conversational range
setb 'Ch1 Gain A' 30
setb 'Ch2 Gain A' 30
setb 'Ch3 Gain A' 30
setb 'Ch4 Gain A' 30
setb 'Ch1 Digital Capture Vol A' 201
setb 'Ch2 Digital Capture Vol A' 201
setb 'Ch3 Digital Capture Vol A' 201
setb 'Ch4 Digital Capture Vol A' 0
