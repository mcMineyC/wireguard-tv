// +build !arm

// Package chachapoly has its own code only for ARMv7.
package chachapoly

import (
	"crypto/cipher"

	"golang.org/x/crypto/chacha20poly1305"
)

func New(key []byte) (cipher.AEAD, error) { return chacha20poly1305.New(key) }
