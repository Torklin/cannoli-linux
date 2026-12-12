/*
 * hcidump - dump HCI ACL packets that carry an A2DP vendor codec capability.
 *
 * bluealsa registers an LHDC v5 endpoint with BlueZ, the phone asks for its
 * capabilities, and BlueZ answers - but nothing in the debug log shows the
 * bytes, so we cannot tell whether our capability structure is what Android
 * expects. bluetoothd is a normal dynamically linked binary (unlike the Go
 * btbridge), so a preload shim does work here.
 *
 * Every HCI ACL packet written to the kernel socket is scanned for the LHDC
 * codec id (0x4C35 little endian = "35 4c"); matches are written to
 * /tmp/hci-caps.log as hex, together with a little context.
 *
 * Build: gcc -shared -fPIC -O2 -o libhcidump.so hcidump.c -ldl
 * Use:   LD_PRELOAD=/tmp/libhcidump.so bluetoothd -n -d
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
#include <sys/types.h>

static ssize_t (*real_write)(int, const void *, size_t);
static ssize_t (*real_send)(int, const void *, size_t, int);

static int logged;

static void dump_packet(const uint8_t *p, size_t n)
{
	FILE *f = fopen("/tmp/hci-caps.log", "a");
	if (f == NULL)
		return;
	fprintf(f, "--- packet %zu bytes ---\n", n);
	fputs("hex: ", f);
	for (size_t i = 0; i < n; i++)
		fprintf(f, "%02x ", p[i]);
	fputc('\n', f);
	fclose(f);
	logged++;
}

/* Scan for the LHDC codec id and dump the packet when it is present. */
static void scan(const uint8_t *p, size_t n)
{
	/* bluetoothd may write to a raw HCI socket without the H4 type byte (the
	 * socket implies it), so do not filter on the first byte. */
	if (n < 8)
		return;
	for (size_t i = 0; i + 1 < n; i++) {
		/* 0x4C35 little endian */
		if (p[i] == 0x35 && p[i + 1] == 0x4c) {
			if (logged < 40)
				dump_packet(p, n);
			return;
		}
	}
}

ssize_t write(int fd, const void *buf, size_t count)
{
	if (!real_write)
		real_write = dlsym(RTLD_NEXT, "write");
	if (count > 8)
		scan(buf, count);
	return real_write(fd, buf, count);
}

ssize_t send(int fd, const void *buf, size_t len, int flags)
{
	if (!real_send)
		real_send = dlsym(RTLD_NEXT, "send");
	if (len > 8)
		scan(buf, len);
	return real_send(fd, buf, len, flags);
}
