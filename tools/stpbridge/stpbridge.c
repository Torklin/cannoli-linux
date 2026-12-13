/*
 * stpbridge - a replacement for btbridge: relay raw H4 between the MediaTek
 * combo chip (/dev/stpbt) and the kernel's virtual HCI (/dev/vhci).
 *
 * btbridge is a closed binary that keeps the unit at ~400 kbit/s. This is the
 * naive replacement: create the vhci device, set its address, then copy bytes
 * both ways with large buffers. It deliberately does NOT download the chip's
 * BT patch - if the chip needs that before answering HCI commands, the device
 * will come up dead and we will know the patch is mandatory.
 *
 * Build: gcc -O2 -pthread -o stpbridge stpbridge.c
 * Use:   stpbridge [-a AA:BB:CC:DD:EE:FF]
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>

/* linux/include/uapi/linux/vhci.h - the numbering differs between kernel
 * generations, so both known variants are tried. */
#define HCI_VHCI_CREATE_OLD _IOW('U', 100, int)      /* 0x40045564 */
#define HCI_VHCI_SET_BDADDR_OLD _IOW('U', 103, bdaddr_t)
#define HCI_VHCI_SET_BDADDR_NEW _IOW('U', 102, bdaddr_t)

typedef struct {
	uint8_t b[6];
} bdaddr_t;

#define BUF 65536

static void logmsg(const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	fprintf(stderr, "stpbridge: ");
	vfprintf(stderr, fmt, ap);
	fprintf(stderr, "\n");
	va_end(ap);
}

static int parse_addr(const char *s, bdaddr_t *a)
{
	unsigned int v[6];
	if (sscanf(s, "%x:%x:%x:%x:%x:%x", &v[0], &v[1], &v[2], &v[3], &v[4], &v[5]) != 6)
		return -1;
	for (int i = 0; i < 6; i++)
		a->b[i] = (uint8_t)v[i];
	return 0;
}

struct dir {
	int from, to;
	const char *name;
	unsigned long bytes;
};

static void *pump(void *arg)
{
	struct dir *d = arg;
	uint8_t *buf = malloc(BUF);
	if (buf == NULL) {
		logmsg("%s: out of memory", d->name);
		return NULL;
	}
	for (;;) {
		ssize_t n = read(d->from, buf, BUF);
		if (n < 0) {
			if (errno == EINTR || errno == EAGAIN)
				continue;
			logmsg("%s: read: %s", d->name, strerror(errno));
			break;
		}
		if (n == 0) {
			logmsg("%s: end of file", d->name);
			break;
		}
		ssize_t off = 0;
		while (off < n) {
			ssize_t w = write(d->to, buf + off, (size_t)(n - off));
			if (w < 0) {
				if (errno == EINTR || errno == EAGAIN)
					continue;
				logmsg("%s: write: %s", d->name, strerror(errno));
				goto out;
			}
			off += w;
		}
		d->bytes += (unsigned long)n;
	}
out:
	free(buf);
	return NULL;
}

int main(int argc, char **argv)
{
	const char *addr = NULL;
	for (int i = 1; i < argc; i++) {
		if (strcmp(argv[i], "-a") == 0 && i + 1 < argc)
			addr = argv[++i];
		else {
			fprintf(stderr, "usage: %s [-a AA:BB:CC:DD:EE:FF]\n", argv[0]);
			return 2;
		}
	}

	int vfd = open("/dev/vhci", O_RDWR);
	if (vfd < 0) {
		logmsg("open /dev/vhci: %s", strerror(errno));
		return 1;
	}

	int vtype = 1; /* HCI_PRIMARY */
	if (ioctl(vfd, HCI_VHCI_CREATE_OLD, &vtype) < 0) {
		logmsg("vhci create: %s", strerror(errno));
		return 1;
	}
	logmsg("vhci device created");

	bdaddr_t bd;
	if (addr != NULL && parse_addr(addr, &bd) == 0) {
		if (ioctl(vfd, HCI_VHCI_SET_BDADDR_OLD, &bd) < 0 &&
				ioctl(vfd, HCI_VHCI_SET_BDADDR_NEW, &bd) < 0)
			logmsg("vhci set address: %s", strerror(errno));
		else
			logmsg("address set to %s", addr);
	}

	int sfd = open("/dev/stpbt", O_RDWR);
	if (sfd < 0) {
		logmsg("open /dev/stpbt: %s", strerror(errno));
		return 1;
	}
	logmsg("relaying stpbt <-> vhci");

	struct dir a = { .from = sfd, .to = vfd, .name = "stp->vhci" };
	struct dir b = { .from = vfd, .to = sfd, .name = "vhci->stp" };
	pthread_t ta, tb;
	pthread_create(&ta, NULL, pump, &a);
	pthread_create(&tb, NULL, pump, &b);
	pthread_join(ta, NULL);
	pthread_join(tb, NULL);
	logmsg("done: %lu bytes up, %lu bytes down", a.bytes, b.bytes);
	return 0;
}
