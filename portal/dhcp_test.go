package main

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testDHCPMode(t *testing.T, script string) (*dhcpMode, *int32) {
	t.Helper()
	dir, err := ioutil.TempDir("", "wg-dhcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	binary := filepath.Join(dir, "bootpd")
	if err := ioutil.WriteFile(binary, []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cable := new(int32)
	dhcp := newDHCPMode(binary, filepath.Join(dir, "etc", "bootpd.plist"), func() []string { return []string{"10.1.1.1", "10.1.1.2"} })
	dhcp.hasAddress = func() bool { return atomic.LoadInt32(cable) == 1 }
	return dhcp, cable
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func TestDHCPServerFollowsTheCable(t *testing.T) {
	dhcp, cable := testDHCPMode(t, "exec sleep 60")
	if err := dhcp.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !dhcp.Enabled() || dhcp.Active() {
		t.Fatalf("without a cable: enabled=%v active=%v", dhcp.Enabled(), dhcp.Active())
	}
	config, err := ioutil.ReadFile(dhcp.configPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<key>dhcp_enabled</key><array><string>en0</string></array>",
		"<key>dhcp_router</key><string>10.77.0.1</string>",
		"<string>10.1.1.1</string><string>10.1.1.2</string>",
	} {
		if !strings.Contains(string(config), want) {
			t.Errorf("config lacks %s", want)
		}
	}
	atomic.StoreInt32(cable, 1)
	waitFor(t, "start with the cable", dhcp.Active)
	atomic.StoreInt32(cable, 0)
	waitFor(t, "stop without the cable", func() bool { return !dhcp.Active() })
	if err := dhcp.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dhcp.configPath); !os.IsNotExist(err) || dhcp.Enabled() {
		t.Fatalf("after off: config error=%v enabled=%v", err, dhcp.Enabled())
	}
}

func TestDHCPServerReportsAnExit(t *testing.T) {
	dhcp, cable := testDHCPMode(t, "exit 3")
	atomic.StoreInt32(cable, 1)
	if err := dhcp.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "error", func() bool { return strings.Contains(dhcp.Error(), "exit status 3") })
	if err := dhcp.SetEnabled(false); err != nil || dhcp.Error() != "" {
		t.Fatalf("off: %v, error %q", err, dhcp.Error())
	}
}

func TestDHCPServerLeavesAForeignConfigAlone(t *testing.T) {
	dhcp, _ := testDHCPMode(t, "exit 0")
	if err := saveConfig(dhcp.configPath, []byte("<plist/>")); err != nil {
		t.Fatal(err)
	}
	if err := dhcp.SetEnabled(true); err == nil || dhcp.Enabled() {
		t.Fatal("overwrote a config that is not ours")
	}
	if data, _ := ioutil.ReadFile(dhcp.configPath); string(data) != "<plist/>" {
		t.Fatalf("config = %q", data)
	}
}
