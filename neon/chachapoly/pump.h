#include <netinet/in.h>
#include <stddef.h>
#include <stdint.h>

// How one direction of the data path works on its own, see pump_arm.c. Holds no pointers, so that Go may own it.
typedef struct {
    int udp, tun;               // both blocking, with a receive timeout
    int ready;                  // 0: hand every packet to Go
    int ipv6;                   // the peer may also use IPv6 inside the tunnel
    uint32_t mtu;
    uint32_t index;             // the receiver index: the peer's when sending, ours when receiving
    unsigned char key[32];
    unsigned char address[4];   // the peer's endpoint
    unsigned short port;
    // Results of one call
    uint32_t packets, failed;
    int error;                  // of the last failed write
    uint64_t bytes;
} wg_pump;

typedef struct { uint64_t last, ring[128]; } wg_replay;     // the memory layout of replay.Filter

uint32_t wg_pump_millis(void);
long wg_pump_send(wg_pump *p, unsigned char *buffer, size_t size, uint64_t *counter, uint32_t *lastSent);
long wg_pump_receive(wg_pump *p, unsigned char *buffer, size_t size, wg_replay *replay, uint32_t *lastReceived,
                     unsigned char fromAddress[4], unsigned short *fromPort);
