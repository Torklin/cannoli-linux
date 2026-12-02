# SSH access

The root filesystem is read-only, so the SSH server is `dropbear` with its host keys regenerated
on every boot in `/tmp`:

```
dropbear -p 22 -s -r /tmp/dropbear/host_ed -r /tmp/dropbear/host_rsa
```

* `-s` disables password logins, keys only.
* The authorized key lives in `/root/.ssh/authorized_keys`, baked into the image at build time.
* `scripts/ssh-start.sh` generates the host keys and starts the daemon from `inittab`.

Because host keys change on reboot, clients complain once per boot; use
`-o UserKnownHostsFile=/dev/null -o StrictHostKeyChecking=no` or pin them differently.

The address is handed out by DHCP (Wi-Fi), so either reserve a lease on the router or look the
device up by its Wi-Fi MAC.
