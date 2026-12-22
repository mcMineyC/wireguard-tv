package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", ":8765", "HTTP listen address")
	advertise := flag.String("advertise", "", "TV IPv4 address shown in pairing URL")
	webDir := flag.String("web", "/usr/local/share/wg-config-portal", "directory containing portal page and QR decoder")
	output := flag.String("out", "/var/mobile/Library/Preferences/WireGuardTV/wireguard.conf", "file path for uploaded raw configuration")
	wireguardGo := flag.String("wireguard-go", "/usr/local/bin/wireguard-go", "wireguard-go executable")
	iface := flag.String("interface", "utun0", "utun interface name to create")
	noTunnel := flag.Bool("no-tunnel", false, "save configs only; do not start or configure WireGuard")
	showLocalToken := flag.Bool("show-local-token", false, "print pairing token; allowed only on loopback listeners")
	flag.Parse()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		log.Fatal("generate upload token: ", err)
	}
	token := hex.EncodeToString(tokenBytes)
	if *showLocalToken && !isLoopbackListener(*listen) {
		log.Fatal("-show-local-token requires a loopback -listen address")
	}

	// The app may start a second portal while one is running. It must not touch the first one's network set-up.
	if !*noTunnel {
		lock, err := os.OpenFile("/var/run/wg-config-portal.lock", os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			log.Fatal("open lock file: ", err)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			log.Fatal("another portal is running")
		}
	}

	router := newRouterMode(
		"/var/run/wg-config-portal.router-state",
		"/var/mobile/Library/Preferences/WireGuardTV-router",
		"/usr/local/bin/vpn-gateway.sh",
		"/usr/local/bin/wg-share-helper",
	)
	if err := router.Recover(); err != nil {
		log.Printf("recover router mode: %v", err)
	}
	// Before looking for the address: with a cable connected, only router mode brings Wi-Fi up.
	if err := router.Resume(); err != nil {
		log.Printf("resume router mode: %v", err)
	}
	defer func() {
		if err := router.Suspend(); err != nil {
			log.Printf("suspend router mode during shutdown: %v", err)
		}
	}()

	host := *advertise
	for attempt := 0; host == ""; attempt++ {
		var err error
		host, err = firstLANIPv4()
		if err == nil {
			break
		}
		if !router.Wanted() || attempt == 60 {
			log.Print("find TV LAN address: ", err, " (pass -advertise)")
			return
		}
		select {
		case <-signals:
			return
		case <-time.After(time.Second):
		}
	}
	port := listenPort(*listen)
	pairingURL := fmt.Sprintf("http://%s/#token=%s", net.JoinHostPort(host, port), token)

	var tunnel *tunnelRuntime
	defer func() {
		if tunnel != nil {
			tunnel.Stop()
		}
	}()
	dhcp := newDHCPMode("/usr/libexec/bootpd", "/Library/Preferences/SystemConfiguration/bootpd.plist", func() []string {
		cfg, _, err := loadCachedConfig(*output)
		if err != nil || cfg == nil {
			return nil
		}
		return cfg.dns
	})
	defer func() {
		if err := dhcp.SetEnabled(false); err != nil {
			log.Printf("stop DHCP server during shutdown: %v", err)
		}
	}()
	var cached *tunnelConfig
	var cachedSize int
	if !*noTunnel {
		var err error
		tunnel, err = startTunnel(*wireguardGo, *iface)
		if err != nil {
			log.Print("start WireGuard: ", err)
			return
		}
		cached, cachedSize, err = loadCachedConfig(*output)
		if err != nil {
			log.Printf("resume cached config failed: %v", err)
		}
	}
	var apply func(*tunnelConfig) error
	var stats func() ([]peerStats, error)
	var clear func() error
	if tunnel != nil {
		apply = tunnel.Apply
		stats = tunnel.PeerStats
		clear = tunnel.Clear
	}
	handler, err := newPortalHandlerWithNetwork(token, *output, *webDir, apply, stats, clear, router, dhcp)
	if err != nil {
		log.Printf("prepare portal: %v", err)
		return
	}
	if cached != nil && tunnel != nil {
		handler.setState(portalState{Configured: true, Status: "connecting"})
	}
	pairingHandler, err := newPairingHandler(pairingURL, handler)
	if err != nil {
		log.Printf("prepare pairing QR: %v", err)
		return
	}

	server := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      40 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	pairingServer := &http.Server{
		Addr:              "127.0.0.1:8766",
		Handler:           pairingHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	log.Printf("Portal page: http://%s:%s/", host, port)
	log.Printf("Pairing QR: http://127.0.0.1:8766/pairing.png (loopback only)")
	if *showLocalToken {
		log.Printf("Local pairing URL: %s", pairingURL)
	}
	log.Printf("Uploaded configs saved to %s", *output)
	if tunnel != nil {
		log.Printf("WireGuard interface %s is ready; peer handshake must succeed within %s.", *iface, handshakeTimeout)
	}
	log.Printf("WARNING: HTTP is unencrypted; use only on a trusted local network.")
	serverErrors := make(chan error, 2)
	go func() { serverErrors <- server.ListenAndServe() }()
	go func() { serverErrors <- pairingServer.ListenAndServe() }()
	if cached != nil && tunnel != nil {
		go handler.resumeCachedConfig(cached, cachedSize)
	}
	if tunnel != nil {
		go func() {
			for range time.Tick(10 * time.Second) {
				handler.reconnectIfBroken(tunnel.DefaultRouteIntact)
			}
		}()
	}
	select {
	case err := <-serverErrors:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = server.Shutdown(ctx)
		_ = pairingServer.Shutdown(ctx)
		cancel()
		if err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server: %v", err)
		}
	case <-signals:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("stop HTTP server: %v", err)
		}
		if err := pairingServer.Shutdown(ctx); err != nil {
			log.Printf("stop pairing server: %v", err)
		}
	}
}

func isLoopbackListener(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func firstLANIPv4() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch value := addr.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			ip = ip.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.Equal(dhcpServerIP) {
				continue
			}
			if isPrivateIPv4(ip) {
				return ip.String(), nil
			}
		}
	}
	return "", fmt.Errorf("no private IPv4 address found")
}

func listenPort(address string) string {
	_, port, err := net.SplitHostPort(address)
	if err == nil {
		return port
	}
	if strings.HasPrefix(address, ":") {
		return strings.TrimPrefix(address, ":")
	}
	return "8765"
}

func isPrivateIPv4(ip net.IP) bool {
	ip = ip.To4()
	return ip != nil &&
		(ip[0] == 10 ||
			(ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31) ||
			(ip[0] == 192 && ip[1] == 168))
}
