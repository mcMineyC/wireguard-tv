package main

import (
	"bufio"
	"io/ioutil"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIPv4Netmask(t *testing.T) {
	tests := []struct {
		prefix int
		want   string
	}{
		{prefix: 32, want: "0xffffffff"},
		{prefix: 24, want: "0xffffff00"},
	}
	for _, test := range tests {
		if got := ipv4Netmask(test.prefix); got != test.want {
			t.Errorf("ipv4Netmask(%d) = %q, want %q", test.prefix, got, test.want)
		}
	}
}

func TestHasIPAddress(t *testing.T) {
	tests := []struct {
		name string
		ip   net.IP
		want bool
	}{
		{name: "IPv4", ip: net.ParseIP("10.0.0.1"), want: true},
		{name: "IPv6", ip: net.ParseIP("2001:db8::1"), want: true},
		{name: "unspecified IPv4", ip: net.IPv4zero},
		{name: "unspecified IPv6", ip: net.IPv6zero},
		{name: "invalid"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			addresses := []net.Addr(nil)
			if test.ip != nil {
				addresses = []net.Addr{&net.IPNet{IP: test.ip}}
			}
			if got := hasIPAddress(addresses); got != test.want {
				t.Fatalf("hasIPAddress() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestBuildRoutePlanFollowsAllowedIPs(t *testing.T) {
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	cfg, err := parseConfig([]byte("[Interface]\nPrivateKey=" + key +
		"\n[Peer]\nPublicKey=" + key +
		"\nEndpoint=198.51.100.12:51820\nAllowedIPs=10.20.30.0/24, 0.0.0.0/0\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildRoutePlan(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.defaultIPv4 || len(plan.networks4) != 1 || len(plan.endpoints4) != 1 {
		t.Fatalf("route plan = %+v, want default, one network, and one endpoint", plan)
	}
	if got, want := plan.networks4[0].String(), "10.20.30.0/24"; got != want {
		t.Fatalf("AllowedIPs network = %s, want %s", got, want)
	}
}

func TestBuildRoutePlanFollowsIPv6AllowedIPs(t *testing.T) {
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	cfg, err := parseConfig([]byte("[Interface]\nPrivateKey=" + key +
		"\n[Peer]\nPublicKey=" + key +
		"\nEndpoint=[2001:db8::1]:51820\nAllowedIPs=::/0, 2001:db8:1::/64\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildRoutePlan(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.defaultIPv6 || len(plan.networks6) != 1 || len(plan.endpoints6) != 1 {
		t.Fatalf("IPv6 route plan = %+v, want default, one network, and one endpoint", plan)
	}
	if got, want := plan.networks6[0].String(), "2001:db8:1::/64"; got != want {
		t.Fatalf("AllowedIPs network = %s, want %s", got, want)
	}
}

func TestRouterModePreservesConnectedLANRoutes(t *testing.T) {
	local := mustParseNetwork(t, "192.168.10.0/24")
	tests := []struct {
		prefix string
		want   bool
	}{
		{prefix: "192.168.10.0/24", want: false},
		{prefix: "192.168.10.0/25", want: false},
		{prefix: "192.168.0.0/16", want: true},
		{prefix: "192.168.11.0/24", want: true},
	}
	for _, test := range tests {
		t.Run(test.prefix, func(t *testing.T) {
			network := mustParseNetwork(t, test.prefix)
			if got := shouldInstallTunnelNetwork(network, []*net.IPNet{local}); got != test.want {
				t.Fatalf("shouldInstallTunnelNetwork(%s) = %v, want %v",
					test.prefix, got, test.want)
			}
		})
	}
}

func TestRouterModeDoesNotRouteDefaultTrafficThroughTunnel(t *testing.T) {
	plan := routePlan{defaultIPv4: true, defaultIPv6: true}
	ipv4, ipv6 := plan.defaultsThroughTunnel(false)
	if !ipv4 || !ipv6 {
		t.Fatalf("normal tunnel defaults = IPv4 %v, IPv6 %v; want both routed", ipv4, ipv6)
	}
	ipv4, ipv6 = plan.defaultsThroughTunnel(true)
	if ipv4 || ipv6 {
		t.Fatalf("router-mode tunnel defaults = IPv4 %v, IPv6 %v; want neither routed", ipv4, ipv6)
	}
}

func mustParseNetwork(t *testing.T, prefix string) *net.IPNet {
	t.Helper()
	_, network, err := net.ParseCIDR(prefix)
	if err != nil {
		t.Fatal(err)
	}
	return network
}

func TestSetUAPI(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-uapi-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "utun-test.sock")
	address, err := net.ResolveUnixAddr("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	request := make(chan string, 1)
	go func() {
		connection, err := listener.AcceptUnix()
		if err != nil {
			request <- "accept error: " + err.Error()
			return
		}
		defer connection.Close()
		_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
		var message strings.Builder
		reader := bufio.NewReader(connection)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				request <- "read error: " + err.Error()
				return
			}
			message.WriteString(line)
			if line == "\n" {
				break
			}
		}
		request <- message.String()
		_, _ = connection.Write([]byte("errno=0\n\n"))
	}()

	if err := setUAPI(socket, []byte("set=1\nprivate_key=abcd\n\n")); err != nil {
		t.Fatal(err)
	}
	if got := <-request; got != "set=1\nprivate_key=abcd\n\n" {
		t.Fatalf("UAPI request = %q", got)
	}
}

func TestParsePeerStats(t *testing.T) {
	response := "errno=0\npublic_key=peer-one\nlast_handshake_time_sec=1700000000\n" +
		"last_handshake_time_nsec=250000000\nrx_bytes=1234\ntx_bytes=5678\n\n" +
		"public_key=peer-two\nlast_handshake_time_sec=0\nlast_handshake_time_nsec=0\n" +
		"rx_bytes=0\ntx_bytes=9"
	peers, err := parsePeerStats(response)
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) != 2 {
		t.Fatalf("peer count = %d, want 2", len(peers))
	}
	if peers[0].PublicKey != "peer-one" {
		t.Fatalf("peer public key = %q, want peer-one", peers[0].PublicKey)
	}
	if got, want := peers[0].LatestHandshake, time.Unix(1700000000, 250000000); !got.Equal(want) {
		t.Fatalf("handshake time = %v, want %v", got, want)
	}
	if peers[0].RxBytes != 1234 || peers[0].TxBytes != 5678 {
		t.Fatalf("peer counters = rx %d, tx %d", peers[0].RxBytes, peers[0].TxBytes)
	}
	if !peers[1].LatestHandshake.IsZero() || peers[1].RxBytes != 0 || peers[1].TxBytes != 9 {
		t.Fatalf("peer without handshake stats = %+v", peers[1])
	}
}

func TestParsePeerStatsRejectsInvalidCounters(t *testing.T) {
	if _, err := parsePeerStats("public_key=peer\nrx_bytes=invalid"); err == nil {
		t.Fatal("invalid peer counter was accepted")
	}
}

func TestHandshakeMustOccurWithinVerificationWindow(t *testing.T) {
	started := time.Unix(1700000000, 0)
	deadline := started.Add(handshakeTimeout)
	tests := []struct {
		name string
		time time.Time
		want bool
	}{
		{name: "before", time: started.Add(-time.Second)},
		{name: "at start", time: started, want: true},
		{name: "within", time: started.Add(time.Second), want: true},
		{name: "at deadline", time: deadline, want: true},
		{name: "after", time: deadline.Add(time.Nanosecond)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := hasVerifiedHandshake([]peerStats{{LatestHandshake: test.time}}, started, deadline)
			if got != test.want {
				t.Fatalf("verified = %v, want %v", got, test.want)
			}
		})
	}
	if hasVerifiedHandshake([]peerStats{{}}, started, deadline) {
		t.Fatal("peer without a handshake was verified")
	}
}
