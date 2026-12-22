package main

import (
	"bytes"
	"fmt"
	"io/ioutil"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The address wg-share-helper gives to Ethernet. packaging/pf.vpn.conf has the same network.
var dhcpServerIP = net.IPv4(10, 77, 0, 1)

const (
	sharedInterface   = "en0"
	fallbackDNSServer = "1.1.1.1"
	// Marks bootpd.plist as ours. A file without it belongs to something else and is left alone.
	dhcpConfigMarker = "WireGuardTV"
)

type dhcpController interface {
	Enabled() bool
	Active() bool
	Interface() string
	Error() string
	SetEnabled(bool) error
}

// dhcpMode serves DHCP to the Ethernet clients with bootpd, the server that iOS brings along.
// bootpd only runs while Ethernet has its address, which is while a cable is connected.
type dhcpMode struct {
	binary     string
	configPath string
	dns        func() []string
	hasAddress func() bool

	opMu      sync.Mutex // one SetEnabled at a time
	mu        sync.Mutex // the fields below
	enabled   bool
	active    bool
	lastError string
	stop      chan struct{}
	done      chan struct{}
}

func newDHCPMode(binary, configPath string, dns func() []string) *dhcpMode {
	return &dhcpMode{binary: binary, configPath: configPath, dns: dns, hasAddress: sharedInterfaceReady}
}

func sharedInterfaceReady() bool {
	iface, err := net.InterfaceByName(sharedInterface)
	if err != nil {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.Equal(dhcpServerIP) {
			return true
		}
	}
	return false
}

func (dhcp *dhcpMode) Enabled() bool {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	return dhcp.enabled
}

// Active reports whether the server is running, not only switched on.
func (dhcp *dhcpMode) Active() bool {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	return dhcp.active
}

func (dhcp *dhcpMode) Interface() string { return sharedInterface }

func (dhcp *dhcpMode) Error() string {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	return dhcp.lastError
}

func (dhcp *dhcpMode) SetEnabled(enabled bool) error {
	dhcp.opMu.Lock()
	defer dhcp.opMu.Unlock()
	if enabled == dhcp.Enabled() {
		return nil
	}
	if !enabled {
		close(dhcp.stop)
		<-dhcp.done
		dhcp.set(func() { dhcp.enabled, dhcp.lastError = false, "" })
		return dhcp.removeConfig()
	}
	_, err := os.Stat(dhcp.binary)
	if err == nil {
		err = dhcp.writeConfig()
	}
	if err != nil {
		dhcp.set(func() { dhcp.lastError = err.Error() })
		return err
	}
	dhcp.stop = make(chan struct{})
	dhcp.done = make(chan struct{})
	dhcp.set(func() { dhcp.enabled, dhcp.lastError = true, "" })
	go dhcp.run(dhcp.stop, dhcp.done)
	return nil
}

func (dhcp *dhcpMode) set(change func()) {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	change()
}

// run starts the server when Ethernet gets its address and stops it when the address goes.
func (dhcp *dhcpMode) run(stop, done chan struct{}) {
	defer close(done)
	var serverStop, serverDone chan struct{}
	stopServer := func() {
		if serverStop != nil {
			close(serverStop)
			<-serverDone
			serverStop = nil
			dhcp.set(func() { dhcp.active = false })
		}
	}
	defer stopServer()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		ready := dhcp.hasAddress()
		if !ready {
			stopServer()
		} else if serverStop == nil {
			serverStop, serverDone = make(chan struct{}), make(chan struct{})
			go func(stop, done chan struct{}) {
				defer close(done)
				superviseProcess(stop, dhcp.command, func(err error) {
					dhcp.set(func() { dhcp.active, dhcp.lastError = false, "DHCP server stopped: "+err.Error() })
				})
			}(serverStop, serverDone)
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func (dhcp *dhcpMode) command() (*exec.Cmd, error) {
	dhcp.set(func() { dhcp.active, dhcp.lastError = true, "" })
	// -d keeps it in the foreground; -i binds it to this interface only.
	return exec.Command(dhcp.binary, "-d", "-i", sharedInterface), nil
}

func (dhcp *dhcpMode) ownsConfig() (bool, error) {
	data, err := ioutil.ReadFile(dhcp.configPath)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return bytes.Contains(data, []byte(dhcpConfigMarker)), nil
}

func (dhcp *dhcpMode) writeConfig() error {
	if ours, err := dhcp.ownsConfig(); err != nil {
		return fmt.Errorf("read DHCP server config: %w", err)
	} else if !ours {
		return fmt.Errorf("%s belongs to another DHCP server set-up", dhcp.configPath)
	}
	var servers []string
	if dhcp.dns != nil {
		servers = dhcp.dns()
	}
	if len(servers) == 0 {
		servers = []string{fallbackDNSServer}
	}
	if err := os.MkdirAll(filepath.Dir(dhcp.configPath), 0755); err != nil {
		return fmt.Errorf("create DHCP server directory: %w", err)
	}
	if err := ioutil.WriteFile(dhcp.configPath, []byte(dhcpServerConfig(servers)), 0644); err != nil {
		return fmt.Errorf("write DHCP server config: %w", err)
	}
	return nil
}

func (dhcp *dhcpMode) removeConfig() error {
	if ours, err := dhcp.ownsConfig(); err != nil || !ours {
		return err
	}
	if err := os.Remove(dhcp.configPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove DHCP server config: %w", err)
	}
	return nil
}

func dhcpServerConfig(dnsServers []string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>bootp_enabled</key><false/>
<key>dhcp_enabled</key><array><string>%s</string></array>
<key>detect_other_dhcp_server</key><false/>
<key>reply_threshold_seconds</key><integer>0</integer>
<key>Subnets</key><array><dict>
<key>name</key><string>%s</string>
<key>allocate</key><true/>
<key>net_address</key><string>10.77.0.0</string>
<key>net_mask</key><string>255.255.255.0</string>
<key>net_range</key><array><string>10.77.0.100</string><string>10.77.0.199</string></array>
<key>lease_min</key><integer>3600</integer>
<key>lease_max</key><integer>3600</integer>
<key>dhcp_router</key><string>%s</string>
<key>dhcp_domain_name_server</key><array><string>%s</string></array>
</dict></array>
</dict></plist>
`, sharedInterface, dhcpConfigMarker, dhcpServerIP, strings.Join(dnsServers, "</string><string>"))
}
