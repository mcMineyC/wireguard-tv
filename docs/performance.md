# Performance on the Apple TV 3

One Cortex-A9 core at about 1 GHz, Wi-Fi on a 5 GHz channel. WireGuard runs in user space (`wireguard-go`, Go 1.14.15),
so every packet costs CPU time for encryption and for passing it between the kernel and the process.

| 2026-12-21, computer on the cable, through the tunnel | Go data path | C data path (current) |
|---|---|---|
| `wireguard-go` CPU time per packet, down | 226 us | 127 us |
| `wireguard-go` CPU time per packet, up | 475 us | 199 us |
| CPU time per packet of the whole TV without its UI, down | 543 us | 413 us |
| CPU time per packet of the whole TV without its UI, up | 916 us | 622 us |
| TCP down, average | 9 Mbit/s (5 to 12) | 12 Mbit/s (7 to 16) |
| TCP up, average | 13 Mbit/s (7 to 16) | 14 Mbit/s (10 to 18) |

The CPU rows are from 1300-byte UDP packets at 8 Mbit/s and repeat within a few percent. TCP is noisy: the server was a
Mac on the same Wi-Fi channel, so each packet was on the air twice. The averages are of 6 and 9 five to seven second runs, without one old-build round (3 to 4 Mbit/s) that other work disturbed;
the difference up is within the noise. Both columns already have NEON and `-tags ios`.

**The Wi-Fi is the limit now.** In the best run, the client got 24.8 Mbit/s of UDP down with the CPU at 66%, and TCP at
16 down and 17 up. The TV itself, without the tunnel, got 26 down and 19 up within the same minute.

| Encryption alone, on the TV | x/crypto | NEON |
|---|---|---|
| 1420-byte packets | 5.4 MB/s | 50.4 MB/s |
| 64-byte packets | 3.4 MB/s | 8.5 MB/s |

## What was changed

- **NEON encryption.** x/crypto has only portable code for 32-bit ARM. Data packets now use OpenSSL 3.0.15's NEON
  ChaCha20 and Poly1305 (`neon/chachapoly`). `neon/generate.sh` generates the assembly from checksummed sources, and
  `patches/wireguard-go-neon.patch` calls it. Handshakes still use x/crypto. It is built in Thumb-2 mode, because the
  iOS form of the assembly does not assemble in ARM mode.
- **Data path in C.** A small UDP relay costs 375 us per packet in Go and 200 in C on this TV: Go's scheduler and network
  poller take about 175 us for each packet, six times as much as encrypting it. `neon/chachapoly/pump_arm.c` therefore
  reads, encrypts or decrypts, and writes packets in a loop, on blocking sockets that Go's poller doesn't know.
  Go still does handshakes, timers and key changes. It gets control back at least every 100 ms during traffic, plus every
  packet that is not an ordinary one of the current session (`device/pump_ios.go` in `patches/wireguard-go-data-path.patch`).
  The loops are only used with a single peer that has `0.0.0.0/0` and an IPv4 endpoint; other configs use Go.
- **Small, reused packet buffers.** `-tags ios` selects wireguard-go's own iOS settings: a fixed pool of 1700-byte buffers
  instead of new 64 KB ones. The speed gain over NEON alone is within measurement noise; it is kept because it limits
  the memory used for buffers. Packets over 1668 bytes no longer fit, so the portal caps the tunnel MTU there.

`neon/chachapoly/chachapoly_test.go` checks the NEON code against an RFC 8439 vector, and against x/crypto at every length
from 0 to 2100 bytes, in place, with damaged messages. `TestPumpCarriesTraffic` runs two devices against each other with key
changes and a removed peer. The C code only exists for the TV's processor, so **both have to be run on the TV**.

## What did not help

- **Fewer goroutines.** Handling a packet in the goroutine that read it saved nothing down and cost 8% more up.
- **Priority.** Programs started over SSH inherit `sshd`'s background class (priority 4), and `nice` can't lift it. The
  launcher now starts the portal as an app, which gives `wireguard-go` priority 31. The speed difference was within noise.
- **Batched packet calls** (`sendmsg_x`, `recvmsg_x`): this kernel refuses them for UDP.
- **Waiting 1 to 3 ms to collect packets:** no cheaper, and it loses some.
- **Connected UDP sockets:** save 2 to 4 us per packet. Not done.

What is left is mostly the kernel: receiving on Ethernet and sending one packet over Wi-Fi costs about 660 us system-wide even
in the plain C relay. Go's CPU profiler doesn't work here (one sample in 7 seconds).

## Measuring

- **Compare CPU time per megabyte, not only speed.** Tunnel speed drifted between 1 and 2 MB/s during one comparison,
  whichever build ran, while plain Wi-Fi stayed steady. CPU time per megabyte stayed comparable.
- **Send a fixed rate of UDP packets** and divide the CPU time by the packets counted on `utun0`. Sample both on the TV at the
  same moments; logging in over SSH for each sample misses the traffic.
- **Alternate the builds in mirrored order** (old, new, new, old), and measure plain Wi-Fi next to them.
- **Use a server on the local network that is not connected to the TV's Ethernet port**, or the traffic may take the cable.
  Send it through the tunnel with `route -n add -host <server> -interface utun0`, and delete that route afterwards.
- Read the CPU time with `ps -o time= -p <pid>` before and after a transfer, and the idle share with `iostat -c 2 -w 4`.

Cipher tests and benchmark for the TV, after `./prepare-wireguard-go.sh` (sign on the TV with `ldid -S` before running):

```sh
cd wireguard-go
CC=$PWD/../toolchain/clang-ios-armv7
GOROOT=$PWD/../go-1.14.15 GOOS=darwin GOARCH=arm GOARM=7 CGO_ENABLED=1 CC=$CC \
  ../go-1.14.15/bin/go test -c -trimpath -ldflags="-linkmode=external -extld=$CC" -tags ios -o neontest ./chachapoly   # and -o devtest ./device
# on the TV: ./neontest -test.v -test.bench .    ./devtest -test.v
```
