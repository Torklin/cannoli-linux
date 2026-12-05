Warning: Permanently added '192.168.88.238' (ED25519) to the list of known hosts.
#!/bin/sh
# Start the acoustic tap detector once the microphone array is up.
#
# The Echo Dot 5's own tap gestures are an audio ML pipeline (FireOS ships
# libtap_detection_ml_pipeline.so and TAP_AUDIO_Config.json, and no accelerometer
# code at all), so listening to the microphones is the same approach Amazon uses.
#
# /etc/tapd.conf may override:
#   TAP_ACTION     shell command to run on a tap (default: toggle the speaker mute)
#   TAP_PEAK       peak threshold (default 6000)
#   TAP_SPK_ON     unmuted Speaker Volume value (default 176 = -12 dB)

[ -f /etc/tapd.conf ] && . /etc/tapd.conf
export TAP_DEV TAP_ACTION TAP_PEAK TAP_SPK_ON TAP_SPK_NUMID TAP_VU TAP_VU_GATE TAP_VU_MAX

# mic-start.sh binds the ADC and sets the mixer path; give it a moment.
for i in $(seq 1 30); do
	[ -e /sys/bus/i2c/drivers/tlv320adc5140/4-004c ] && break
	sleep 1
done

exec python3 /usr/local/bin/tapd.py