package main

import (
	"errors"
	"fmt"
	"io/ioutil"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	dhcpServerIP  = net.IPv4(10, 77, 0, 1)
	dhcpMask      = net.IPv4Mask(255, 255, 255, 0)
	dhcpPoolStart = net.IPv4(10, 77, 0, 100)
	dhcpPoolEnd   = net.IPv4(10, 77, 0, 199)
)

type dhcpController interface {
	Enabled() bool
	Interface() string
	Error() string
	SetEnabled(bool) error
}

type dhcpMode struct {
	mu            sync.Mutex
	interfaceFile string
	binary        string
	configPath    string
	leasePath     string
	enabled       bool
	iface         string
	lastError     string
	cmd           *exec.Cmd
	done          chan struct{}
}

func newDHCPMode(interfaceFile, binary, configPath, leasePath string) *dhcpMode {
	return &dhcpMode{
		interfaceFile: interfaceFile,
		binary:        binary,
		configPath:    configPath,
		leasePath:     leasePath,
	}
}

func (dhcp *dhcpMode) Enabled() bool {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	return dhcp.enabled
}

func (dhcp *dhcpMode) Interface() string {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	if dhcp.iface != "" {
		return dhcp.iface
	}
	iface, err := readDHCPInterface(dhcp.interfaceFile)
	if err != nil {
		return ""
	}
	return iface
}

func (dhcp *dhcpMode) Error() string {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	return dhcp.lastError
}

func (dhcp *dhcpMode) SetEnabled(enabled bool) error {
	dhcp.mu.Lock()
	defer dhcp.mu.Unlock()
	if !enabled {
		if err := dhcp.stopLocked(); err != nil {
			return err
		}
		dhcp.lastError = ""
		return nil
	}
	if dhcp.enabled {
		return nil
	}

	ifaceName, err := readDHCPInterface(dhcp.interfaceFile)
	if err != nil {
		return err
	}
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return fmt.Errorf("find DHCP interface %q: %w", ifaceName, err)
	}
	if err := validateDHCPInterface(iface); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dhcp.configPath), 0700); err != nil {
		return fmt.Errorf("create DHCP server directory: %w", err)
	}
	if err := ioutil.WriteFile(dhcp.configPath, []byte(dhcpServerConfig(iface.Name, dhcp.leasePath)), 0600); err != nil {
		return fmt.Errorf("write DHCP server config: %w", err)
	}
	if _, err := os.Stat(dhcp.binary); err != nil {
		_ = os.Remove(dhcp.configPath)
		return fmt.Errorf("dnsmasq not found at %s; install dnsmasq to serve DHCP: %w", dhcp.binary, err)
	}

	cmd := exec.Command(dhcp.binary, "--no-daemon", "--conf-file="+dhcp.configPath)
	cmd.Stdout = log.Writer()
	cmd.Stderr = log.Writer()
	if err := cmd.Start(); err != nil {
		_ = os.Remove(dhcp.configPath)
		return fmt.Errorf("start DHCP server: %w", err)
	}
	done := make(chan struct{})
	dhcp.cmd = cmd
	dhcp.done = done
	dhcp.iface = iface.Name
	dhcp.enabled = true
	dhcp.lastError = ""
	go dhcp.waitForExit(cmd, done)

	select {
	case <-done:
		dhcp.cmd = nil
		dhcp.done = nil
		dhcp.iface = ""
		dhcp.enabled = false
		dhcp.lastError = "dnsmasq exited during startup; check portal logs"
		return fmt.Errorf("DHCP server exited during startup; check dnsmasq logs")
	case <-time.After(250 * time.Millisecond):
		return nil
	}
}

func (dhcp *dhcpMode) waitForExit(cmd *exec.Cmd, done chan struct{}) {
	err := cmd.Wait()
	close(done)
	dhcp.mu.Lock()
	unexpected := false
	if dhcp.cmd == cmd {
		dhcp.cmd = nil
		dhcp.done = nil
		dhcp.iface = ""
		dhcp.enabled = false
		unexpected = true
		if err != nil {
			dhcp.lastError = fmt.Sprintf("dnsmasq stopped unexpectedly: %v", err)
		} else {
			dhcp.lastError = "dnsmasq stopped unexpectedly"
		}
	}
	dhcp.mu.Unlock()
	if unexpected && err != nil {
		log.Printf("DHCP server exited: %v", err)
	}
}

func (dhcp *dhcpMode) stopLocked() error {
	if dhcp.cmd != nil && dhcp.cmd.Process != nil {
		cmd, done := dhcp.cmd, dhcp.done
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("stop DHCP server: %w", err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("kill DHCP server: %w", err)
			}
			<-done
		}
	}
	dhcp.cmd = nil
	dhcp.done = nil
	dhcp.iface = ""
	dhcp.enabled = false
	if err := os.Remove(dhcp.configPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove DHCP server config: %w", err)
	}
	return nil
}

func readDHCPInterface(path string) (string, error) {
	data, err := ioutil.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("DHCP server needs an Ethernet interface name in %s: %w", path, err)
	}
	iface := strings.TrimSpace(string(data))
	if iface == "" || strings.ContainsAny(iface, "\r\n\t ") {
		return "", fmt.Errorf("invalid DHCP interface name in %s", path)
	}
	for _, character := range iface {
		if !((character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			character == '_' || character == '.' || character == '-') {
			return "", fmt.Errorf("invalid DHCP interface name %q", iface)
		}
	}
	return iface, nil
}

func validateDHCPInterface(iface *net.Interface) error {
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 ||
		strings.HasPrefix(iface.Name, "utun") {
		return fmt.Errorf("DHCP interface %q must be an up physical interface", iface.Name)
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return fmt.Errorf("read DHCP interface addresses: %w", err)
	}
	if err := validateDHCPAddresses(addrs); err != nil {
		return fmt.Errorf("DHCP interface %q: %w", iface.Name, err)
	}
	return nil
}

func validateDHCPAddresses(addrs []net.Addr) error {
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || !ipNet.IP.To4().Equal(dhcpServerIP) {
			continue
		}
		ones, bits := ipNet.Mask.Size()
		if bits == 32 && ones == 24 {
			return nil
		}
	}
	return fmt.Errorf("must have static address 10.77.0.1/24")
}

func dhcpServerConfig(iface, leasePath string) string {
	netmask := net.IP(dhcpMask).String()
	return fmt.Sprintf(`port=0
interface=%s
bind-interfaces
dhcp-authoritative
dhcp-range=%s,%s,%s,12h
dhcp-option=option:subnet-mask,%s
dhcp-option=3
dhcp-option=6
dhcp-leasefile=%s
`, iface, dhcpPoolStart.String(), dhcpPoolEnd.String(), netmask, netmask, leasePath)
}
