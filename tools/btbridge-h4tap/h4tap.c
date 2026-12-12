/*
 * h4tap - count HCI (H4) packets crossing a file descriptor, from a preload shim.
 *
 * btbridge is a binary without sources: it relays raw H4 packets between /dev/stpbt (the
 * MediaTek chip over SDIO) and /dev/vhci (the kernel's virtual HCI). What we cannot see from
 * outside is whether the chip hands LDAC media to us at all. If it does and the kernel never
 * receives it, btbridge is at fault; if it does not, the chip or the SDIO path is.
 *
 * Only ACL packets are parsed properly (type, handle, length) because those carry the audio.
 * Other packet types are counted by their first byte, which is enough for orientation.
 *
 * Build:  armv7 gcc -shared -fPIC -O2 -o libh4tap.so h4tap.c -ldl
 * Use:    LD_PRELOAD=/tmp/libh4tap.so btbridge
 * Output: /tmp/h4tap.log, rewritten every few hundred packets.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <sys/types.h>

#define MAXFD 512

struct side {
	int known;
	int is_chip;
	unsigned long packets[6];  /* indexed by H4 type byte */
	unsigned long bytes;
	unsigned long acl_payload;
};

/* ACL assembly state per fd */
struct acl {
	int state;       /* 0 = between packets, 1 = in header, 2 = in payload */
	int got;
	int want;
	unsigned char hdr[4];
};

static struct side sides[MAXFD];
static struct acl acls[MAXFD];
static long counter;
static unsigned long dumped;

static ssize_t (*real_read)(int, void *, size_t);
static ssize_t (*real_write)(int, const void *, size_t);
static int (*real_open)(const char *, int, ...);
static int (*real_open64)(const char *, int, ...);

static int classify(const char *path)
{
	if (path && strstr(path, "stpbt"))
		return 1;
	if (path && strstr(path, "vhci"))
		return 2;
	return 0;
}

static void dump(void)
{
	FILE *f;
	int i;
	if (!f && 0)
		return;
	f = fopen("/tmp/h4tap.log", "w");
	if (!f)
		return;
	fprintf(f, "t=%ld reads=%ld\n", (long)time(NULL), counter);
	for (i = 0; i < MAXFD; i++) {
		if (!sides[i].known)
			continue;
		fprintf(f, "fd%d %s bytes=%lu acl_pkts=%lu acl_payload=%lu cmd=%lu evt=%lu\n",
			i, sides[i].is_chip ? "chip->host" : "host->chip",
			sides[i].bytes, sides[i].packets[2], sides[i].acl_payload,
			sides[i].packets[1], sides[i].packets[4]);
	}
	fclose(f);
}

static void note_fd(int fd, int kind)
{
	char link[64], target[256];
	ssize_t n;
	if (fd < 0 || fd >= MAXFD || kind == 0)
		return;
	sides[fd].known = 1;
	sides[fd].is_chip = (kind == 1);
	(void)link;
	(void)target;
	(void)n;
}

static void remember(int fd)
{
	char link[64], target[256];
	ssize_t n;
	int kind;
	if (fd < 0 || fd >= MAXFD || sides[fd].known)
		return;
	snprintf(link, sizeof(link), "/proc/self/fd/%d", fd);
	n = readlink(link, target, sizeof(target) - 1);
	if (n <= 0)
		return;
	target[n] = 0;
	kind = classify(target);
	if (kind)
		note_fd(fd, kind);
}

/* Parse a chunk of H4 stream. Handles ACL properly; other types counted per first byte. */
static void parse(int fd, const unsigned char *p, size_t n)
{
	size_t i = 0;
	struct acl *a = &acls[fd];

	sides[fd].bytes += n;

	while (i < n) {
		if (a->state == 0) {
			unsigned char type = p[i++];
			if (type < 1 || type > 5)
				continue;
			sides[fd].packets[type]++;
			if (type != 2)
				continue;               /* not ACL: the rest is skipped by type only */
			a->state = 1;
			a->got = 0;
			a->want = 4;                /* handle(2) + length(2) */
			continue;
		}
		if (a->state == 1) {
			a->hdr[a->got++] = p[i++];
			if (a->got == a->want) {
				a->want = a->hdr[2] | (a->hdr[3] << 8);
				sides[fd].acl_payload += a->want;
				a->got = 0;
				a->state = (a->want > 0) ? 2 : 0;
			}
			continue;
		}
		/* state 2: payload */
		{
			size_t avail = n - i;
			size_t take = ((size_t)a->want <= avail) ? (size_t)a->want : avail;
			i += take;
			a->want -= (int)take;
			if (a->want == 0)
				a->state = 0;
		}
	}
}

ssize_t read(int fd, void *buf, size_t count)
{
	ssize_t r;
	if (!real_read)
		real_read = dlsym(RTLD_NEXT, "read");
	r = real_read(fd, buf, count);
	if (r > 0 && fd < MAXFD) {
		counter++;
		remember(fd);
		if (sides[fd].known && sides[fd].is_chip)
			parse(fd, buf, (size_t)r);
		if ((counter % 200) == 0)
			dump();
	}
	return r;
}

ssize_t write(int fd, const void *buf, size_t count)
{
	ssize_t r;
	if (!real_write)
		real_write = dlsym(RTLD_NEXT, "write");
	if (count > 0 && fd < MAXFD) {
		remember(fd);
		if (sides[fd].known && !sides[fd].is_chip)
			parse(fd, buf, count);
	}
	r = real_write(fd, buf, count);
	return r;
}

static int do_open(const char *path, int flags, mode_t mode, int use64)
{
	int fd;
	if (use64) {
		if (!real_open64)
			real_open64 = dlsym(RTLD_NEXT, "open64");
		fd = real_open64(path, flags, mode);
	} else {
		if (!real_open)
			real_open = dlsym(RTLD_NEXT, "open");
		fd = real_open(path, flags, mode);
	}
	note_fd(fd, classify(path));
	return fd;
}

int open(const char *path, int flags, ...)
{
	mode_t mode = 0;
	va_list ap;
	if (flags & 0100) { /* O_CREAT */
		va_start(ap, flags);
		mode = va_arg(ap, mode_t);
		va_end(ap);
	}
	return do_open(path, flags, mode, 0);
}

int open64(const char *path, int flags, ...)
{
	mode_t mode = 0;
	va_list ap;
	if (flags & 0100) {
		va_start(ap, flags);
		mode = va_arg(ap, mode_t);
		va_end(ap);
	}
	return do_open(path, flags, mode, 1);
}
