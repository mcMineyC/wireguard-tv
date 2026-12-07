package main

import (
	"bytes"
	"io/ioutil"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestReadDHCPInterfaceValidatesName(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-dhcp-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "interface")
	if err := ioutil.WriteFile(path, []byte(" en1 \n"), 0600); err != nil {
		t.Fatal(err)
	}
	iface, err := readDHCPInterface(path)
	if err != nil || iface != "en1" {
		t.Fatalf("readDHCPInterface() = %q, %v; want en1", iface, err)
	}
	if err := ioutil.WriteFile(path, []byte("en1;dhcp-range=0.0.0.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readDHCPInterface(path); err == nil {
		t.Fatal("accepted invalid interface name")
	}
}

func TestValidateDHCPAddressesRequiresDedicatedSubnet(t *testing.T) {
	valid := &net.IPNet{IP: net.IPv4(10, 77, 0, 1), Mask: net.CIDRMask(24, 32)}
	if err := validateDHCPAddresses([]net.Addr{valid}); err != nil {
		t.Fatalf("valid DHCP address rejected: %v", err)
	}
	invalid := &net.IPNet{IP: net.IPv4(192, 168, 1, 2), Mask: net.CIDRMask(24, 32)}
	if err := validateDHCPAddresses([]net.Addr{invalid}); err == nil {
		t.Fatal("accepted address outside dedicated DHCP subnet")
	}
}

func TestDHCPServerConfigUsesDedicatedPoolWithoutDefaultGateway(t *testing.T) {
	config := dhcpServerConfig("en1", "/var/run/dnsmasq.leases")
	for _, line := range []string{
		"port=0",
		"interface=en1",
		"dhcp-range=10.77.0.100,10.77.0.199,255.255.255.0,12h",
		"dhcp-option=3",
		"dhcp-option=6",
		"dhcp-leasefile=/var/run/dnsmasq.leases",
	} {
		if !bytes.Contains([]byte(config), []byte(line)) {
			t.Errorf("DHCP config missing %q:\n%s", line, config)
		}
	}
	if bytes.Contains([]byte(config), []byte("option:router")) {
		t.Fatalf("DHCP config advertises a default gateway:\n%s", config)
	}
}

func TestDHCPServerStopReapsProcessAndRemovesConfig(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-dhcp-stop-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	configPath := filepath.Join(dir, "dnsmasq.conf")
	if err := ioutil.WriteFile(configPath, []byte("config"), 0600); err != nil {
		t.Fatal(err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sleep, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	dhcp := &dhcpMode{
		configPath: configPath,
		enabled:    true,
		iface:      "en1",
		cmd:        cmd,
		done:       done,
	}
	go dhcp.waitForExit(cmd, done)
	if err := dhcp.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if dhcp.Enabled() {
		t.Fatal("DHCP server remained enabled after stop")
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("DHCP config remains after stop: %v", err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("DHCP process was not reaped")
	}
}
