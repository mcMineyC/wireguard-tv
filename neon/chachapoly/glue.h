#include <stddef.h>

// out has room for n bytes, plus 16 for the tag when sealing. out == in is allowed.
void wg_chachapoly_seal(unsigned char *out, const unsigned char *in, size_t n, const unsigned char *ad, size_t adLen,
                        const unsigned char nonce[12], const unsigned char key[32]);
// in has n bytes and then the tag. Returns 0, and writes nothing, when the tag is wrong.
int wg_chachapoly_open(unsigned char *out, const unsigned char *in, size_t n, const unsigned char *ad, size_t adLen,
                       const unsigned char nonce[12], const unsigned char key[32]);
