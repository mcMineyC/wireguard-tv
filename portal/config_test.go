package main

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseConfigPreservesInterfaceAddressAndBuildsUAPI(t *testing.T) {
	privateKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x11", 32)))
	publicKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x22", 32)))
	presharedKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x33", 32)))
	raw := "[Interface]\n" +
		"PrivateKey = " + privateKey + "\n" +
		"Address = 10.11.12.13/24\n" +
		"DNS = 192.0.2.53\n" +
		"MTU = 1420\n" +
		"\n[Peer]\n" +
		"PublicKey = " + publicKey + "\n" +
		"PresharedKey = " + presharedKey + "\n" +
		"Endpoint = [2001:db8::1]:51820\n" +
		"AllowedIPs = 10.20.30.0/24\n" +
		"PersistentKeepalive = 25\n"

	cfg, err := parseConfig([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.addresses[0].ip.String(), "10.11.12.13"; got != want {
		t.Fatalf("interface address = %s, want host address %s", got, want)
	}
	if !cfg.allows([]byte{10, 20, 30, 1}) {
		t.Fatal("AllowedIPs should cover test address")
	}
	if cfg.mtu != 1420 || len(cfg.peers) != 1 || cfg.peers[0].keepalive != 25 {
		t.Fatalf("parsed interface/peer settings incomplete: %+v", cfg)
	}
	uapi := string(cfg.uapi())
	for _, line := range []string{
		"private_key=" + strings.Repeat("11", 32),
		"public_key=" + strings.Repeat("22", 32),
		"preshared_key=" + strings.Repeat("33", 32),
		"endpoint=[2001:db8::1]:51820",
		"allowed_ip=10.20.30.0/24",
		"persistent_keepalive_interval=25",
	} {
		if !strings.Contains(uapi, line+"\n") {
			t.Errorf("UAPI missing %q", line)
		}
	}
}

func TestParseConfigRejectsHooksAndMissingAllowedIPs(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x11", 32)))
	base := "[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key + "\n"
	if _, err := parseConfig([]byte(base + "AllowedIPs=10.0.0.0/8\nPostUp=touch /tmp/x\n")); err == nil {
		t.Fatal("expected command hooks to be rejected")
	}
	if _, err := parseConfig([]byte(base)); err == nil {
		t.Fatal("expected missing AllowedIPs to be rejected")
	}
}

func TestHandshakeUAPIAddsTemporaryKeepaliveWithoutChangingConfig(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x11", 32)))
	raw := "[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key +
		"\nEndpoint=192.0.2.1:51820\nAllowedIPs=10.0.0.0/8\n"
	cfg, err := parseConfig([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg.uapiWithoutKeepalives()), "persistent_keepalive_interval=0\n") ||
		!strings.Contains(string(cfg.uapiForHandshake()), "persistent_keepalive_interval=1\n") {
		t.Fatal("handshake UAPI does not initiate a WireGuard keepalive")
	}
	if strings.Contains(string(cfg.uapi()), "persistent_keepalive_interval=1\n") {
		t.Fatal("temporary handshake keepalive changed configured settings")
	}
}

func TestParseConfigCollectsIPv4DNSServers(t *testing.T) {
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	cfg, err := parseConfig([]byte("[Interface]\nPrivateKey=" + key + "\nDNS = 10.0.0.1, home.lan, fd00::1\nDNS=10.0.0.2\n[Peer]\nPublicKey=" + key + "\nAllowedIPs=0.0.0.0/0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.dns) != 2 || cfg.dns[0] != "10.0.0.1" || cfg.dns[1] != "10.0.0.2" {
		t.Fatalf("dns = %v", cfg.dns)
	}
}

func TestParseConfigCapsMTU(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for given, want := range map[string]int{"1420": 1420, "1668": 1668, "9000": 1668} {
		cfg, err := parseConfig([]byte("[Interface]\nPrivateKey=" + key + "\nMTU=" + given + "\n[Peer]\nPublicKey=" + key + "\nAllowedIPs=0.0.0.0/0\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.mtu != want {
			t.Errorf("MTU %s became %d, want %d", given, cfg.mtu, want)
		}
	}
}
