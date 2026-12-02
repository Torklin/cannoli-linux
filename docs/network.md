# Wi-Fi

Wi-Fi is brought up by `/etc/mt76-start.sh` (which also applies the AFE switch from
`docs/audio.md`), because the MediaTek driver needs a long firmware handshake and the rootfs is
read-only.

## Steps performed at boot

```sh
# 1. driver stack (all modules come from the stock kernel tree / vendor modules)
insmod /lib/modules/5.4.86/cfg80211.ko ieee80211_regdom=RU
insmod /lib/modules/5.4.86/mac80211.ko
insmod /lib/modules/vendor/wlan_mt7663_sdio.ko

# 2. the vendor driver waits ~60 s for its firmware config before wlan0 appears
for i in $(seq 1 40); do [ -e /sys/class/net/wlan0 ] && break; sleep 3; done

# 3. supplicant + DHCP
ip link set wlan0 up
wpa_supplicant -B -i wlan0 -c /etc/wpa_supplicant.conf
udhcpc -i wlan0 -n -t 6 -q          # retried 3 times
```

`/etc/resolv.conf` is a symlink into `/tmp` (read-only rootfs) and is filled with public DNS
servers by the same script.

## Configuration file

`/etc/wpa_supplicant.conf`:

```
ctrl_interface=/tmp/wpa_supplicant
update_config=1

network={
	ssid="YourNetwork"
	psk="YourPassword"
}

# an open hotspot works too, useful for a first boot / recovery
network={
	ssid="PhoneHotspot"
	key_mgmt=NONE
}
```

A template is in `scripts/wpa_supplicant.conf.example`.

## Changing the network

* Either edit `/etc/wpa_supplicant.conf` **in the image** (it is on the read-only squashfs, so this
  means rebuilding and reflashing),
* or, on a running device, use the control socket:

```sh
wpa_cli -p /tmp/wpa_supplicant -i wlan0 scan
wpa_cli -p /tmp/wpa_supplicant -i wlan0 add_network
wpa_cli -p /tmp/wpa_supplicant -i wlan0 set_network 0 ssid '"YourNetwork"'
wpa_cli -p /tmp/wpa_supplicant -i wlan0 set_network 0 psk '"YourPassword"'
wpa_cli -p /tmp/wpa_supplicant -i wlan0 enable_network 0
wpa_cli -p /tmp/wpa_supplicant -i wlan0 save_config   # writes back to /etc/wpa_supplicant.conf
```

`save_config` only persists if the filesystem is writable — with the read-only squashfs it fails,
so for a permanent change rebuild the image.

## Access

The address comes from DHCP on `wlan0` (see `docs/ssh.md` for the SSH side). To pin it, either
reserve a lease on the router by the Wi-Fi MAC, or add a static configuration to
`mt76-start.sh` instead of `udhcpc`:

```sh
ip addr add 192.168.88.120/24 dev wlan0
ip route add default via 192.168.88.1
```

## Checking the link

```sh
iw dev wlan0 link
ip -4 addr show wlan0
cat /proc/net/wireless
cat /tmp/start.log          # mt76-start.sh log
```
