package chachapoly

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math/rand"
	"runtime"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"
)

// RFC 8439, section 2.8.2.
func TestRFCVector(t *testing.T) {
	key, _ := hex.DecodeString("808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	nonce, _ := hex.DecodeString("070000004041424344454647")
	ad, _ := hex.DecodeString("50515253c0c1c2c3c4c5c6c7")
	text := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	want := "d31a8d34648e60db7b86afbc53ef7ec2a4aded51296e08fea9e2b5a736ee62d63dbea45e8ca9671282fafb69da92728b" +
		"1a71de0a9e060b2905d6a5b67ecd3b3692ddbd7f2d778b8c9803aee328091b58fab324e4fad675945585808b4831d7bc" +
		"3ff4def08e4b7a9de576d26586cec64b61161ae10b594f09e26a7e902ecbd0600691"
	a, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(a.Seal(nil, nonce, text, ad)); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// Every length around the block sizes, at every alignment, in place as WireGuard does it, against x/crypto.
func TestAgainstReference(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	key, nonce, ad := make([]byte, 32), make([]byte, 12), make([]byte, 40)
	for n := 0; n <= 2100; n++ {
		random.Read(key)
		random.Read(nonce)
		random.Read(ad)
		ours, _ := New(key)
		reference, _ := chacha20poly1305.New(key)
		text := make([]byte, n)
		random.Read(text)
		extra := ad[:random.Intn(len(ad))]
		if n%2 == 0 {
			extra = nil
		}
		want := reference.Seal(nil, nonce, text, extra)

		offset := n % 17
		buffer := make([]byte, offset+n+16)
		copy(buffer[offset:], text)
		sealed := ours.Seal(buffer[:offset], nonce, buffer[offset:offset+n], extra)
		if !bytes.Equal(sealed[offset:], want) {
			t.Fatalf("seal differs at length %d, offset %d", n, offset)
		}
		content := buffer[offset:]
		content[random.Intn(len(content))] ^= 1 << uint(random.Intn(8))
		damaged := append([]byte(nil), content...)
		if _, err := ours.Open(content[:0], nonce, content, extra); err == nil {
			t.Fatalf("accepted a changed message of length %d", n)
		}
		if runtime.GOARCH == "arm" && !bytes.Equal(content, damaged) { // x/crypto clears it instead
			t.Fatalf("a rejected message of length %d was written to", n)
		}
		copy(content, want)
		opened, err := ours.Open(content[:0], nonce, content, extra)
		if err != nil || !bytes.Equal(opened, text) {
			t.Fatalf("open failed at length %d: %v", n, err)
		}
	}
}

func TestShortMessageIsRejected(t *testing.T) {
	a, _ := New(make([]byte, 32))
	if _, err := a.Open(nil, make([]byte, 12), make([]byte, 15), nil); err == nil {
		t.Fatal("accepted a message without a tag")
	}
}

func BenchmarkSeal(b *testing.B) {
	for _, n := range []int{64, 1420} {
		buffer, nonce := make([]byte, n+16), make([]byte, 12)
		ours, _ := New(make([]byte, 32))
		reference, _ := chacha20poly1305.New(make([]byte, 32))
		b.Run(fmt.Sprintf("neon-%d", n), func(b *testing.B) {
			b.SetBytes(int64(n))
			for i := 0; i < b.N; i++ {
				ours.Seal(buffer[:0], nonce, buffer[:n], nil)
			}
		})
		b.Run(fmt.Sprintf("go-%d", n), func(b *testing.B) {
			b.SetBytes(int64(n))
			for i := 0; i < b.N; i++ {
				reference.Seal(buffer[:0], nonce, buffer[:n], nil)
			}
		})
	}
}
