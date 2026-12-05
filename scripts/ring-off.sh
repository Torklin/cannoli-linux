Warning: Permanently added '192.168.88.238' (ED25519) to the list of known hosts.
#!/bin/sh
# Userspace owns the ring: the kernel attaches the vendor boot-anim trigger from
# linux,default-trigger, and it repaints whatever we write. Drop the trigger.
i=0
while [ $i -lt 120 ]; do
	n=$(ls /sys/class/leds 2>/dev/null | grep -c 'ledmod_')
	[ "$n" -ge 12 ] && break
	sleep 0.25
	i=$((i+1))
done
for t in /sys/class/leds/*ledmod_*/trigger; do
	[ -e "$t" ] && echo none > "$t" 2>/dev/null
done
