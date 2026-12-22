// Package chachapoly is ChaCha20-Poly1305 (RFC 8439) with NEON code for ARMv7, for WireGuard's data packets.
// golang.org/x/crypto has only portable code for this processor. Every ARMv7 Apple device has NEON.
package chachapoly

/*
// Thumb-2, because the iOS form of the assembly does not assemble in ARM mode.
#cgo CFLAGS: -O2 -mthumb -Wno-atomic-alignment
#include "glue.h"
*/
import "C"

import (
	"crypto/cipher"
	"errors"
	"unsafe"
)

const (
	keySize   = 32
	nonceSize = 12
	tagSize   = 16
)

var errOpen = errors.New("chachapoly: message authentication failed")

type aead struct{ key [keySize]byte }

// New returns the cipher for a 32-byte key.
func New(key []byte) (cipher.AEAD, error) {
	if len(key) != keySize {
		return nil, errors.New("chachapoly: bad key length")
	}
	a := new(aead)
	copy(a.key[:], key)
	return a, nil
}

func (a *aead) NonceSize() int { return nonceSize }
func (a *aead) Overhead() int  { return tagSize }

func pointer(b []byte) *C.uchar {
	if len(b) == 0 {
		return nil
	}
	return (*C.uchar)(unsafe.Pointer(&b[0]))
}

// grow returns dst with n more bytes, and those bytes.
func grow(dst []byte, n int) (all, tail []byte) {
	total := len(dst) + n
	if cap(dst) >= total {
		all = dst[:total]
	} else {
		all = make([]byte, total)
		copy(all, dst)
	}
	return all, all[len(dst):]
}

// Seal may work in place: dst's free space may be exactly where plaintext is, as cipher.AEAD allows.
func (a *aead) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	if len(nonce) != nonceSize {
		panic("chachapoly: bad nonce length")
	}
	all, out := grow(dst, len(plaintext)+tagSize)
	C.wg_chachapoly_seal(pointer(out), pointer(plaintext), C.size_t(len(plaintext)),
		pointer(additionalData), C.size_t(len(additionalData)), pointer(nonce), pointer(a.key[:]))
	return all
}

func (a *aead) Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) {
	if len(nonce) != nonceSize {
		panic("chachapoly: bad nonce length")
	}
	if len(ciphertext) < tagSize {
		return nil, errOpen
	}
	n := len(ciphertext) - tagSize
	all, out := grow(dst, n)
	if C.wg_chachapoly_open(pointer(out), pointer(ciphertext), C.size_t(n),
		pointer(additionalData), C.size_t(len(additionalData)), pointer(nonce), pointer(a.key[:])) == 0 {
		return nil, errOpen
	}
	return all, nil
}
