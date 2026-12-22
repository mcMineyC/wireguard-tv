package chachapoly

/*
#include "pump.h"
*/
import "C"

import (
	"crypto/cipher"
	"syscall"
	"unsafe"
)

// Pump is one direction of the data path, see pump_arm.c. Only one goroutine may use it at a time.
type Pump struct{ c C.wg_pump }

// Setup prepares the next Send or Receive. Without a cipher, every packet comes back.
func (p *Pump) Setup(udp, tun, mtu int, ipv6 bool, session cipher.AEAD, index uint32, address [4]byte, port int) {
	p.c = C.wg_pump{udp: C.int(udp), tun: C.int(tun), mtu: C.uint32_t(mtu), index: C.uint32_t(index), port: C.ushort(port)}
	if ipv6 {
		p.c.ipv6 = 1
	}
	if a, ok := session.(*aead); ok {
		p.c.ready = 1
		for i, b := range a.key {
			p.c.key[i] = C.uchar(b)
		}
	}
	for i, b := range address {
		p.c.address[i] = C.uchar(b)
	}
}

// Results of the last Send or Receive: packets handled without Go, their bytes on the wire, and failed writes.
func (p *Pump) Results() (packets, bytes uint64, failed int, err error) {
	return uint64(p.c.packets), uint64(p.c.bytes), int(p.c.failed), syscall.Errno(p.c.error)
}

func result(n C.long) (int, error) {
	if n < 0 {
		return 0, syscall.Errno(-n)
	}
	return int(n), nil
}

// Send works until there is a packet for Go, at buffer[16:16+n], or a timeout, with n = 0.
func (p *Pump) Send(buffer []byte, counter *uint64, lastSent *uint32) (n int, err error) {
	return result(C.wg_pump_send(&p.c, pointer(buffer), C.size_t(len(buffer)), (*C.uint64_t)(counter),
		(*C.uint32_t)(lastSent)))
}

// Receive works until there is a message for Go, or a timeout, with n = 0. replay points to a replay.Filter.
func (p *Pump) Receive(buffer []byte, replay unsafe.Pointer, lastReceived *uint32) (n int, from [4]byte, port int, err error) {
	var fromPort C.ushort
	n, err = result(C.wg_pump_receive(&p.c, pointer(buffer), C.size_t(len(buffer)), (*C.wg_replay)(replay),
		(*C.uint32_t)(lastReceived), (*C.uchar)(unsafe.Pointer(&from[0])), &fromPort))
	return n, from, int(fromPort), err
}

// Millis is the clock of lastSent and lastReceived.
func Millis() uint32 { return uint32(C.wg_pump_millis()) }
