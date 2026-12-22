# Performance on the Apple TV 3

One Cortex-A9 core at about 1 GHz, Wi-Fi on a 5 GHz channel. WireGuard runs in user space (`wireguard-go`, Go 1.14.15),
so every packet costs CPU time for encryption and for passing it between the kernel and the process.

| 2026-12-21 | Before | NEON | NEON and `-tags ios` (current) |
|---|---|---|---|
| Encryption alone, 1420-byte packets | 5.4 MB/s | 50.4 MB/s | |
| Encryption alone, 64-byte packets | 3.4 MB/s | 8.5 MB/s | |
| Tunnel, to the TV | 16.3 Mbit/s | 18.8 Mbit/s | 19.2 Mbit/s |
| Tunnel, from the TV | 14.7 Mbit/s | 17.5 Mbit/s | 17.5 Mbit/s |
| `wireguard-go` CPU time per MB, to the TV | 0.26 s | 0.18 s | 0.17 s |
| `wireguard-go` CPU time per MB, from the TV | 0.30 s | 0.22 s | 0.22 s |

The tunnel rows are averages of two 5-second transfers per direction (three for the current build). Without the tunnel,
the same Wi-Fi carried about 25 Mbit/s to the TV and 23 from it.

## What was changed

- **NEON encryption.** x/crypto has only portable code for 32-bit ARM. Data packets now use OpenSSL 3.0.15's NEON
  ChaCha20 and Poly1305 (`neon/chachapoly`). `neon/generate.sh` generates the assembly from checksummed sources, and
  `patches/wireguard-go-neon.patch` calls it. Handshakes still use x/crypto. It is built in Thumb-2 mode, because the
  iOS form of the assembly does not assemble in ARM mode.
- **Small, reused packet buffers.** `-tags ios` selects wireguard-go's own iOS settings: a fixed pool of 1700-byte buffers
  instead of new 64 KB ones. The speed gain over NEON alone is within measurement noise; it is kept because it limits
  the memory used for buffers. Packets over 1668 bytes no longer fit, so the portal caps the tunnel MTU there.

`neon/chachapoly/chachapoly_test.go` checks the NEON code against an RFC 8439 vector, and against x/crypto at every length
from 0 to 2100 bytes, in place, with damaged messages. It passes on the TV itself.

## What limits it now

The CPU is still about 97% busy during a transfer. `wireguard-go` accounts for a bit under half of that and `curl`, the test
program on the TV, for about a tenth. The rest shows up under no process. It is probably the kernel's network code, but
that is not confirmed. Go's CPU profiler does not help here: it recorded one sample in 7 seconds.

Encryption is now a small part: at 50 MB/s it takes about 0.02 s of the 0.17 to 0.22 s per MB. A faster cipher would
gain little; fewer system calls and copies per packet are the next thing to look at.

**A computer behind router mode is much slower than the TV itself:** about 5 to 8 Mbit/s down and 9 to 13 up, with the CPU
at 100%. `wireguard-go` then uses 0.54 s per MB down, three times as much. The cable is clean (100 Mbit/s, no loss), and
`netstat -s -p udp` shows packets dropped because the UDP socket's buffer was full. The UI (`backboardd` and `AppleTV`)
takes 15 to 30% of the CPU all the time.

What was tried or looked at:

- **Priority.** Programs started over SSH inherit `sshd`'s background class (priority 4), and `nice` can't lift it. The
  launcher now starts the portal as an app, which gives `wireguard-go` priority 31. The speed difference was within noise.
- **Batched packet calls** (`sendmsg_x`, `recvmsg_x`): this kernel refuses them for UDP.
- **Connected UDP sockets:** save 2 to 4 microseconds per packet. Not done.
- **Next, not started:** each packet passes through three goroutines per direction and stops and restarts timers. With one
  core that is probably mostly overhead. Encrypt and send directly in the TUN reader, decrypt and write directly in the UDP
  reader (one lock per peer for the replay filter), make `Timer` in `device/timers.go` lazy, and avoid the address
  allocated for each received packet.

## Measuring

- **Compare CPU time per megabyte, not only speed.** Tunnel speed drifted between 1 and 2 MB/s during one comparison,
  whichever build ran, while plain Wi-Fi stayed steady. CPU time per megabyte stayed comparable.
- **Alternate the builds in mirrored order** (old, new, new, old), and measure plain Wi-Fi next to them.
- **Use a server on the local network that is not connected to the TV's Ethernet port**, or the traffic may take the cable.
  Send it through the tunnel with `route -n add -host <server> -interface utun0`, and delete that route afterwards.
- Read the CPU time with `ps -o time= -p <pid>` before and after a transfer, and the idle share with `iostat -c 2 -w 4`.

Cipher tests and benchmark for the TV, after `./prepare-wireguard-go.sh` (sign on the TV with `ldid -S` before running):

```sh
cd wireguard-go
CC=$PWD/../toolchain/clang-ios-armv7
GOROOT=$PWD/../go-1.14.15 GOOS=darwin GOARCH=arm GOARM=7 CGO_ENABLED=1 CC=$CC \
  ../go-1.14.15/bin/go test -c -trimpath -ldflags="-linkmode=external -extld=$CC" -o neontest ./chachapoly
# on the TV: ./neontest -test.v -test.bench .
```
