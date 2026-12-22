// The AEAD construction of RFC 8439 around OpenSSL's ChaCha20 and Poly1305 for ARMv7.

#include "glue.h"
#include <stdint.h>
#include <string.h>

#define ARMV7_NEON (1 << 0)
unsigned int OPENSSL_armcap_P = ARMV7_NEON;     // the assembly picks its NEON code by this

typedef void (*blocks_t)(void *state, const unsigned char *in, size_t n, uint32_t padBit);
typedef void (*emit_t)(void *state, unsigned char tag[16], const uint32_t pad[4]);
typedef struct { blocks_t blocks; emit_t emit; } poly_functions;

void ChaCha20_ctr32(unsigned char *out, const unsigned char *in, size_t n, const uint32_t key[8], const uint32_t counter[4]);
int poly1305_init(void *state, const unsigned char key[16], poly_functions *functions);
void poly1305_blocks(void *state, const unsigned char *in, size_t n, uint32_t padBit);
void poly1305_emit(void *state, unsigned char tag[16], const uint32_t pad[4]);

// ARMv7 iOS is little-endian; memcpy because the input may be unaligned.
static void loadWords(uint32_t *words, const unsigned char *bytes, size_t n) { memcpy(words, bytes, n); }

// Not optimized away, unlike memset of a variable that is never read again.
static void wipe(void *p, size_t n) {
    volatile unsigned char *b = p;
    while (n--) *b++ = 0;
}

static void addPadded(void *state, blocks_t blocks, const unsigned char *in, size_t n) {
    size_t whole = n & ~(size_t)15;
    if (whole) blocks(state, in, whole, 1);
    if (n > whole) {
        unsigned char last[16] = {0};
        memcpy(last, in + whole, n - whole);
        blocks(state, last, 16, 1);
    }
}

static void computeTag(unsigned char tag[16], const unsigned char *cipher, size_t n, const unsigned char *ad, size_t adLen,
                       const uint32_t key[8], const uint32_t counter[4]) {
    uint64_t state[24];         // OpenSSL's size: 192 bytes, aligned to 8
    unsigned char block[64] = {0};
    uint32_t pad[4];
    uint64_t lengths[2] = {adLen, n};
    poly_functions f = {poly1305_blocks, poly1305_emit};

    ChaCha20_ctr32(block, block, sizeof block, key, counter);       // block 0 is the Poly1305 key
    if (!poly1305_init(state, block, &f)) { f.blocks = poly1305_blocks; f.emit = poly1305_emit; }
    loadWords(pad, block + 16, 16);
    addPadded(state, f.blocks, ad, adLen);
    addPadded(state, f.blocks, cipher, n);
    f.blocks(state, (const unsigned char *)lengths, 16, 1);
    f.emit(state, tag, pad);
    wipe(state, sizeof state);
    wipe(block, sizeof block);
    wipe(pad, sizeof pad);
}

static void crypt(unsigned char *out, const unsigned char *in, size_t n, const uint32_t key[8], uint32_t counter[4]) {
    counter[0] = 1;
    if (n) ChaCha20_ctr32(out, in, n, key, counter);
}

void wg_chachapoly_seal(unsigned char *out, const unsigned char *in, size_t n, const unsigned char *ad, size_t adLen,
                        const unsigned char nonce[12], const unsigned char key[32]) {
    uint32_t k[8], counter[4] = {0};
    loadWords(k, key, 32);
    loadWords(counter + 1, nonce, 12);
    crypt(out, in, n, k, counter);
    counter[0] = 0;
    computeTag(out + n, out, n, ad, adLen, k, counter);
    wipe(k, sizeof k);
}

int wg_chachapoly_open(unsigned char *out, const unsigned char *in, size_t n, const unsigned char *ad, size_t adLen,
                       const unsigned char nonce[12], const unsigned char key[32]) {
    uint32_t k[8], counter[4] = {0};
    unsigned char tag[16], different = 0;
    loadWords(k, key, 32);
    loadWords(counter + 1, nonce, 12);
    computeTag(tag, in, n, ad, adLen, k, counter);
    for (int i = 0; i < 16; i++) different |= tag[i] ^ in[n + i];
    if (!different) crypt(out, in, n, k, counter);
    wipe(k, sizeof k);
    return !different;
}
