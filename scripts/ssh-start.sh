#!/bin/sh
# dropbear on :22, key-only root login.  Host keys are regenerated every boot into /tmp because
# the root filesystem is read-only.  See docs/ssh.md.

mkdir -p /tmp/dropbear
[ -f /tmp/dropbear/host_ed ] || /usr/bin/dropbearkey -t ed25519 -f /tmp/dropbear/host_ed >/dev/null 2>&1
[ -f /tmp/dropbear/host_rsa ] || /usr/bin/dropbearkey -t rsa -s 2048 -f /tmp/dropbear/host_rsa >/dev/null 2>&1
exec /usr/sbin/dropbear -p 22 -s \
	-r /tmp/dropbear/host_ed -r /tmp/dropbear/host_rsa >/tmp/dropbear.log 2>&1
