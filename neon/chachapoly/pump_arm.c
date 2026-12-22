// WireGuard's data path for one core. Go's scheduler and network poller cost about 175 microseconds per packet on the
// Apple TV 3, more than everything else wireguard-go does. So these loops read, encrypt or decrypt, and write packets
// without returning to Go, for up to STINT milliseconds. Whatever is not an ordinary packet of the current session goes
// back to Go unchanged, and so does the first packet after a pause. That bounds how long a replaced key or a removed
// peer is still used here.

#include "glue.h"
#include "pump.h"
#include <errno.h>
#include <mach/mach_time.h>
#include <sys/socket.h>
#include <unistd.h>

// The iPhoneOS SDK has no memset for this processor, hence the volatile and the missing initializers.

#define STINT 100
#define HEADER 16
#define TAG 16
#define REJECT_AFTER_MESSAGES (UINT64_MAX - (1 << 13))
#define WINDOW (127 * 64)

uint32_t wg_pump_millis(void) {
    static mach_timebase_info_data_t base;
    if (!base.denom) mach_timebase_info(&base);
    return (uint32_t)(mach_absolute_time() / 1000 * base.numer / base.denom / 1000);
}

static void put32(unsigned char *p, uint32_t v) { for (int i = 0; i < 4; i++) p[i] = v >> 8 * i; }
static uint32_t get32(const unsigned char *p) { return p[0] | p[1] << 8 | p[2] << 16 | (uint32_t)p[3] << 24; }

// The same as replay.Filter.ValidateCounter.
static int validate(wg_replay *f, uint64_t counter) {
    if (counter >= REJECT_AFTER_MESSAGES) return 0;
    uint64_t block = counter >> 6;
    if (counter > f->last) {
        uint64_t current = f->last >> 6, steps = block - current;
        if (steps > 128) steps = 128;
        for (uint64_t i = current + 1; i <= current + steps; i++) f->ring[i & 127] = 0;
        f->last = counter;
    } else if (f->last - counter > WINDOW) {
        return 0;
    }
    uint64_t bit = (uint64_t)1 << (counter & 63), *word = &f->ring[block & 127];
    if (*word & bit) return 0;
    *word |= bit;
    return 1;
}

static long failure(void) { return errno == EAGAIN || errno == EINTR ? 0 : -errno; }

// Returns the length of a packet at buffer + HEADER that Go has to send, 0 after a timeout, or -errno.
long wg_pump_send(wg_pump *p, unsigned char *buffer, size_t size, uint64_t *counter, uint32_t *lastSent) {
    uint32_t start = wg_pump_millis();
    struct sockaddr_in to;
    to.sin_len = sizeof to;
    to.sin_family = AF_INET;
    to.sin_port = htons(p->port);
    put32((unsigned char *)to.sin_zero, 0);
    put32((unsigned char *)to.sin_zero + 4, 0);
    unsigned char *address = (unsigned char *)&to.sin_addr, *packet = buffer + HEADER;
    for (int i = 0; i < 4; i++) address[i] = p->address[i];
    for (;;) {
        // utun puts 4 bytes with the address family before each packet.
        ssize_t n = read(p->tun, packet - 4, size - HEADER - TAG + 4);
        if (n < 0) return failure();
        if (n <= 4) continue;
        uint32_t length = n - 4, now = wg_pump_millis(), version = packet[0] >> 4;
        if (!p->ready || now - start > STINT || length > p->mtu || !(version == 4 || (version == 6 && p->ipv6)))
            return length;
        uint64_t number = __atomic_fetch_add(counter, 1, __ATOMIC_SEQ_CST);
        if (number >= REJECT_AFTER_MESSAGES) return length;

        uint32_t padded = (length + 15) & ~15u;
        if (padded > p->mtu) padded = p->mtu;
        while (length < padded) ((volatile unsigned char *)packet)[length++] = 0;
        unsigned char nonce[12];
        put32(nonce, 0);
        put32(nonce + 4, (uint32_t)number);
        put32(nonce + 8, (uint32_t)(number >> 32));
        put32(buffer, 4);
        put32(buffer + 4, p->index);
        put32(buffer + 8, (uint32_t)number);
        put32(buffer + 12, (uint32_t)(number >> 32));
        wg_chachapoly_seal(packet, packet, length, 0, 0, nonce, p->key);
        if (sendto(p->udp, buffer, HEADER + length + TAG, 0, (struct sockaddr *)&to, sizeof to) < 0) {
            p->failed++;
            p->error = errno;
        } else {
            p->bytes += HEADER + length + TAG;
        }
        p->packets++;
        __atomic_store_n(lastSent, now, __ATOMIC_SEQ_CST);
    }
}

// Returns the length of a message in buffer that Go has to handle, with its sender; 0 after a timeout, or -errno.
long wg_pump_receive(wg_pump *p, unsigned char *buffer, size_t size, wg_replay *replay, uint32_t *lastReceived,
                     unsigned char fromAddress[4], unsigned short *fromPort) {
    uint32_t start = wg_pump_millis();
    for (;;) {
        struct sockaddr_in from;
        socklen_t fromSize = sizeof from;
        ssize_t n = recvfrom(p->udp, buffer, size, 0, (struct sockaddr *)&from, &fromSize);
        if (n < 0) return failure();
        const unsigned char *address = (const unsigned char *)&from.sin_addr;
        uint32_t now = wg_pump_millis();
        int same = ntohs(from.sin_port) == p->port;
        for (int i = 0; i < 4; i++) same &= address[i] == p->address[i];
        if (!p->ready || !same || now - start > STINT || n < HEADER + TAG || get32(buffer) != 4 ||
            get32(buffer + 4) != p->index) {
            for (int i = 0; i < 4; i++) fromAddress[i] = address[i];
            *fromPort = ntohs(from.sin_port);
            if (n == 0) continue;
            return n;
        }

        unsigned char nonce[12], *packet = buffer + HEADER;
        put32(nonce, 0);
        for (int i = 0; i < 8; i++) nonce[4 + i] = buffer[8 + i];
        uint32_t length = n - HEADER - TAG;
        if (!wg_chachapoly_open(packet, packet, length, 0, 0, nonce, p->key)) continue;
        if (!validate(replay, get32(buffer + 8) | (uint64_t)get32(buffer + 12) << 32)) continue;
        p->bytes += n;
        p->packets++;
        __atomic_store_n(lastReceived, now, __ATOMIC_SEQ_CST);

        // Strip the padding. Every source address is the peer's, or Go would not have set ready.
        uint32_t real = 0, family = AF_INET;
        if (length >= 20 && packet[0] >> 4 == 4) {
            real = packet[2] << 8 | packet[3];
            if (real < 20) continue;
        } else if (length >= 40 && packet[0] >> 4 == 6 && p->ipv6) {
            real = (packet[4] << 8 | packet[5]) + 40;
            family = AF_INET6;
        }
        if (real == 0 || real > length) continue;       // also keepalives
        packet[-4] = packet[-3] = packet[-2] = 0;
        packet[-1] = family;
        if (write(p->tun, packet - 4, real + 4) < 0) {
            p->failed++;
            p->error = errno;
        }
    }
}
