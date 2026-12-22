package main

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/route"
)

const handshakeTimeout = 30 * time.Second

type tunnelRuntime struct {
	iface   string
	socket  string
	cmd     *exec.Cmd
	done    chan error
	mu      sync.Mutex
	applyMu sync.Mutex
	routes  *routeState
	config  *tunnelConfig
}

type peerStats struct {
	PublicKey       string    `json:"public_key"`
	LatestHandshake time.Time `json:"latest_handshake"`
	RxBytes         uint64    `json:"rx_bytes"`
	TxBytes         uint64    `json:"tx_bytes"`
}

type routePlan struct {
	networks4   []*net.IPNet
	networks6   []*net.IPNet
	endpoints4  []net.IP
	endpoints6  []net.IP
	defaultIPv4 bool
	defaultIPv6 bool
}

type routeInfo struct {
	destination string
	gateway     string
	iface       string
}

type managedRoute struct {
	deleteArgs  []string
	restoreArgs []string
	ipv6        *managedIPv6Route
}

type managedIPv6Route struct {
	network    *net.IPNet
	gateway    route.Addr
	ifaceIndex int
	flags      int
	restore    bool
}

type ipv6RouteInfo struct {
	network    *net.IPNet
	gateway    route.Addr
	ifaceIndex int
	flags      int
}

type routeState struct {
	iface               string
	ifaceIndex          int
	originalDefault     routeInfo
	defaultChanged      bool
	originalIPv6Default *ipv6RouteInfo
	ipv6DefaultAdded    bool
	ipv6DefaultChanged  bool
	managed             []managedRoute
	uplinkScoped        *net.Interface // has our second default route, see addUplinkScopedDefault
	uplinkGateway       net.IP
}

func startTunnel(binary, iface string) (*tunnelRuntime, error) {
	if _, err := os.Stat(binary); err != nil {
		return nil, fmt.Errorf("wireguard-go not available at %s: %w", binary, err)
	}
	socket := filepath.Join("/var/run/wireguard", iface+".sock")
	if _, err := os.Stat(socket); err == nil {
		return nil, fmt.Errorf("WireGuard UAPI socket already exists: %s", socket)
	}

	cmd := exec.Command(binary, "-f", iface)
	cmd.Env = setEnvironment(os.Environ(), "WG_UAPI_SOCKET_GID", "501")
	cmd.Stdout = log.Writer()
	cmd.Stderr = log.Writer()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start wireguard-go: %w", err)
	}
	runtime := &tunnelRuntime{
		iface:  iface,
		socket: socket,
		cmd:    cmd,
		done:   make(chan error, 1),
	}
	go func() { runtime.done <- cmd.Wait() }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-runtime.done:
			return nil, fmt.Errorf("wireguard-go exited during startup: %w", err)
		default:
		}
		if _, err := os.Stat(socket); err == nil {
			return runtime, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	runtime.Stop()
	return nil, fmt.Errorf("timed out waiting for WireGuard UAPI socket %s", socket)
}

func setEnvironment(environment []string, name, value string) []string {
	prefix := name + "="
	filtered := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		if !strings.HasPrefix(entry, prefix) {
			filtered = append(filtered, entry)
		}
	}
	return append(filtered, prefix+value)
}

func (runtime *tunnelRuntime) Stop() {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.cmd == nil || runtime.cmd.Process == nil {
		return
	}
	if runtime.routes != nil {
		if err := runtime.routes.cleanup(); err != nil {
			log.Printf("restore routes: %v", err)
		}
		runtime.routes = nil
	}
	_ = runtime.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-runtime.done:
	case <-time.After(3 * time.Second):
		_ = runtime.cmd.Process.Kill()
		<-runtime.done
	}
}

func (runtime *tunnelRuntime) Apply(cfg *tunnelConfig) error {
	runtime.applyMu.Lock()
	defer runtime.applyMu.Unlock()

	runtime.mu.Lock()
	plan, err := buildRoutePlan(cfg)
	if err != nil {
		runtime.mu.Unlock()
		return err
	}
	runtime.config = cfg
	if err := configureAddresses(runtime.iface, cfg); err != nil {
		cleanupErr := runtime.clearAppliedConfigLocked()
		runtime.mu.Unlock()
		if cleanupErr != nil {
			return fmt.Errorf("%v; rollback failed: %w", err, cleanupErr)
		}
		return err
	}
	if err := runtime.configureRoutes(plan); err != nil {
		cleanupErr := runtime.clearAppliedConfigLocked()
		runtime.mu.Unlock()
		if cleanupErr != nil {
			return fmt.Errorf("%v; rollback failed: %w", err, cleanupErr)
		}
		return err
	}
	started := time.Now()
	deadline := started.Add(handshakeTimeout)
	if err := setUAPI(runtime.socket, cfg.uapiWithoutKeepalives()); err != nil {
		cleanupErr := runtime.clearAppliedConfigLocked()
		runtime.mu.Unlock()
		if cleanupErr != nil {
			return fmt.Errorf("prepare peer handshake: %v; rollback failed: %w", err, cleanupErr)
		}
		return fmt.Errorf("prepare peer handshake: %w", err)
	}
	if err := setUAPI(runtime.socket, cfg.uapiForHandshake()); err != nil {
		cleanupErr := runtime.clearAppliedConfigLocked()
		runtime.mu.Unlock()
		if cleanupErr != nil {
			return fmt.Errorf("apply WireGuard peer settings: %v; rollback failed: %w", err, cleanupErr)
		}
		return fmt.Errorf("apply WireGuard peer settings: %w", err)
	}
	runtime.mu.Unlock()

	for time.Now().Before(deadline) {
		peers, err := getPeerStats(runtime.socket)
		if err == nil {
			if hasVerifiedHandshake(peers, started, deadline) {
				if err := setUAPI(runtime.socket, cfg.uapi()); err != nil {
					if clearErr := runtime.clearAppliedConfig(); clearErr != nil {
						return fmt.Errorf("restore configured keepalive: %v; clear unverified configuration: %w", err, clearErr)
					}
					return fmt.Errorf("restore configured keepalive: %w", err)
				}
				return nil
			}
		} else {
			log.Printf("read WireGuard peer stats while waiting for handshake: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	timeoutErr := fmt.Errorf("no successful WireGuard handshake within %s", handshakeTimeout)
	if err := runtime.clearAppliedConfig(); err != nil {
		return fmt.Errorf("%v; failed to clear unverified configuration: %w", timeoutErr, err)
	}
	return timeoutErr
}

func (runtime *tunnelRuntime) PeerStats() ([]peerStats, error) {
	return getPeerStats(runtime.socket)
}

func (runtime *tunnelRuntime) Clear() error {
	runtime.applyMu.Lock()
	defer runtime.applyMu.Unlock()

	return runtime.clearAppliedConfig()
}

// DefaultRouteIntact is false when the system took the default route back from the tunnel, as it does when Wi-Fi
// rejoins. Always true for a config that doesn't route everything.
func (runtime *tunnelRuntime) DefaultRouteIntact() bool {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.routes == nil || !runtime.routes.defaultChanged {
		return true
	}
	current, err := getRoute("default")
	return err == nil && current.iface == runtime.iface
}

func (runtime *tunnelRuntime) clearAppliedConfig() error {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return runtime.clearAppliedConfigLocked()
}

func (runtime *tunnelRuntime) clearAppliedConfigLocked() error {
	var failures []string
	if err := setUAPI(runtime.socket, []byte("set=1\nreplace_peers=true\n\n")); err != nil {
		failures = append(failures, fmt.Sprintf("remove WireGuard peers: %v", err))
	}
	if runtime.routes != nil {
		if err := runtime.routes.cleanup(); err != nil {
			failures = append(failures, fmt.Sprintf("restore routes: %v", err))
		} else {
			runtime.routes = nil
		}
	}
	if runtime.config != nil {
		if err := removeAddresses(runtime.iface, runtime.config); err != nil {
			failures = append(failures, err.Error())
		} else {
			runtime.config = nil
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

func getPeerStats(socket string) ([]peerStats, error) {
	response, err := getUAPI(socket, []byte("get=1\n\n"))
	if err != nil {
		return nil, err
	}
	return parsePeerStats(response)
}

func hasVerifiedHandshake(peers []peerStats, started, deadline time.Time) bool {
	for _, peer := range peers {
		if !peer.LatestHandshake.IsZero() &&
			!peer.LatestHandshake.Before(started) &&
			!peer.LatestHandshake.After(deadline) {
			return true
		}
	}
	return false
}

func parsePeerStats(response string) ([]peerStats, error) {
	var peers []peerStats
	var current *peerStats
	for _, line := range strings.Split(response, "\n") {
		separator := strings.IndexByte(line, '=')
		if separator < 0 {
			continue
		}
		key, value := line[:separator], line[separator+1:]
		if key == "public_key" {
			peers = append(peers, peerStats{})
			current = &peers[len(peers)-1]
			current.PublicKey = value
			continue
		}
		if current == nil {
			continue
		}
		var err error
		switch key {
		case "last_handshake_time_sec":
			seconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse WireGuard handshake time: %w", err)
			}
			if seconds > 0 {
				current.LatestHandshake = time.Unix(seconds, 0)
			}
		case "last_handshake_time_nsec":
			nanoseconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse WireGuard handshake time: %w", err)
			}
			if !current.LatestHandshake.IsZero() {
				current.LatestHandshake = current.LatestHandshake.Add(time.Duration(nanoseconds))
			}
		case "rx_bytes":
			current.RxBytes, err = strconv.ParseUint(value, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse WireGuard received bytes: %w", err)
			}
		case "tx_bytes":
			current.TxBytes, err = strconv.ParseUint(value, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse WireGuard transmitted bytes: %w", err)
			}
		}
	}
	return peers, nil
}

func getUAPI(socket string, message []byte) (string, error) {
	connection, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return "", err
	}
	if _, err := connection.Write(message); err != nil {
		return "", err
	}
	reader := bufio.NewReader(connection)
	var response strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		if line == "\n" || line == "\r\n" {
			break
		}
		response.WriteString(line)
	}
	result := strings.TrimSpace(response.String())
	for _, line := range strings.Split(result, "\n") {
		if strings.HasPrefix(line, "errno=") && line != "errno=0" {
			return "", fmt.Errorf("UAPI response %q", result)
		}
	}
	return result, nil
}

func buildRoutePlan(cfg *tunnelConfig) (routePlan, error) {
	plan := routePlan{}
	seenNetworks := make(map[string]bool)
	seenEndpoints := make(map[string]bool)
	seenIPv6Networks := make(map[string]bool)
	seenIPv6Endpoints := make(map[string]bool)
	for _, peer := range cfg.peers {
		if peer.endpoint != "" {
			host, _, err := net.SplitHostPort(peer.endpoint)
			if err != nil {
				return routePlan{}, fmt.Errorf("invalid WireGuard endpoint")
			}
			if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
				addEndpoint(&plan, seenEndpoints, seenIPv6Endpoints, ip)
			} else {
				ips, err := net.LookupIP(host)
				if err != nil {
					return routePlan{}, fmt.Errorf("resolve WireGuard endpoint")
				}
				for _, ip := range ips {
					addEndpoint(&plan, seenEndpoints, seenIPv6Endpoints, ip)
				}
			}
		}
		for _, network := range peer.allowedIPs {
			prefix, bits := network.Mask.Size()
			if ipv4 := network.IP.To4(); ipv4 != nil {
				if bits != 32 {
					return routePlan{}, fmt.Errorf("invalid IPv4 AllowedIPs prefix")
				}
				canonical := &net.IPNet{IP: ipv4.Mask(network.Mask), Mask: network.Mask}
				if prefix == 0 {
					plan.defaultIPv4 = true
					continue
				}
				if !seenNetworks[canonical.String()] {
					seenNetworks[canonical.String()] = true
					plan.networks4 = append(plan.networks4, canonical)
				}
				continue
			}
			ipv6 := network.IP.To16()
			if ipv6 == nil || bits != 128 {
				return routePlan{}, fmt.Errorf("invalid IPv6 AllowedIPs prefix")
			}
			canonical := &net.IPNet{IP: ipv6.Mask(network.Mask), Mask: network.Mask}
			if prefix == 0 {
				plan.defaultIPv6 = true
				continue
			}
			if !seenIPv6Networks[canonical.String()] {
				seenIPv6Networks[canonical.String()] = true
				plan.networks6 = append(plan.networks6, canonical)
			}
		}
	}
	return plan, nil
}

func addEndpoint(plan *routePlan, seenIPv4, seenIPv6 map[string]bool, ip net.IP) {
	value := ip.String()
	if ipv4 := ip.To4(); ipv4 != nil {
		if !seenIPv4[value] {
			seenIPv4[value] = true
			plan.endpoints4 = append(plan.endpoints4, append(net.IP(nil), ipv4...))
		}
		return
	}
	if ipv6 := ip.To16(); ipv6 != nil && !seenIPv6[value] {
		seenIPv6[value] = true
		plan.endpoints6 = append(plan.endpoints6, append(net.IP(nil), ipv6...))
	}
}

func (runtime *tunnelRuntime) configureRoutes(plan routePlan) error {
	if runtime.routes != nil {
		if err := runtime.routes.cleanup(); err != nil {
			return fmt.Errorf("clear previous WireGuard routes: %w", err)
		}
		runtime.routes = nil
	}
	state := &routeState{iface: runtime.iface}
	if iface, err := net.InterfaceByName(runtime.iface); err == nil {
		state.ifaceIndex = iface.Index
	} else {
		return fmt.Errorf("find WireGuard interface: %w", err)
	}
	runtime.routes = state
	fail := func(err error) error {
		if cleanupErr := state.cleanup(); cleanupErr != nil {
			err = fmt.Errorf("%v; route rollback failed: %w", err, cleanupErr)
		}
		runtime.routes = nil
		return err
	}
	localNetworks4, localNetworks6, err := physicalInterfaceNetworks(runtime.iface)
	if err != nil {
		return fail(fmt.Errorf("read physical interface networks: %w", err))
	}
	defaultIPv4, defaultIPv6 := plan.defaultIPv4, plan.defaultIPv6
	if defaultIPv4 {
		original, err := getRoute("default")
		if err != nil {
			return fail(fmt.Errorf("read original default route: %w", err))
		}
		if original.iface == runtime.iface {
			return fail(fmt.Errorf("default route already points to WireGuard; physical gateway unavailable"))
		}
		if !original.isUplink() {
			return fail(errNoUplink)
		}
		state.originalDefault = original
	}
	if defaultIPv6 {
		original, err := getIPv6Route(net.IPv6zero)
		if err != nil {
			return fail(fmt.Errorf("read original IPv6 default route: %w", err))
		}
		if original != nil && original.ifaceIndex == state.ifaceIndex {
			return fail(fmt.Errorf("IPv6 default route already points to WireGuard; physical gateway unavailable"))
		}
		state.originalIPv6Default = original
	}
	for _, endpoint := range plan.endpoints4 {
		if err := state.addEndpointBypass(endpoint); err != nil {
			return fail(err)
		}
	}
	for _, endpoint := range plan.endpoints6 {
		if plan.defaultIPv6 || len(plan.networks6) > 0 {
			if err := state.addIPv6EndpointBypass(endpoint); err != nil {
				return fail(err)
			}
		}
	}
	for _, network := range plan.networks4 {
		if !shouldInstallTunnelNetwork(network, localNetworks4) {
			continue
		}
		if err := state.addAllowedNetwork(network); err != nil {
			return fail(err)
		}
	}
	for _, network := range plan.networks6 {
		if !shouldInstallTunnelNetwork(network, localNetworks6) {
			continue
		}
		if err := state.addIPv6AllowedNetwork(network); err != nil {
			return fail(err)
		}
	}
	if defaultIPv4 {
		if err := runCommand("route", "-n", "change", "default", "-interface", runtime.iface); err != nil {
			return fail(fmt.Errorf("route IPv4 default through WireGuard: %w", err))
		}
		state.defaultChanged = true
		// Only for reaching the Apple TV itself, so the tunnel is fine without it.
		if err := state.addUplinkScopedDefault(); err != nil {
			log.Printf("the Apple TV can't be reached over %s from other networks: %v", state.originalDefault.iface, err)
		}
	}
	if defaultIPv6 {
		network := &net.IPNet{IP: net.IPv6zero, Mask: net.CIDRMask(0, 128)}
		if state.originalIPv6Default == nil {
			if err := setIPv6Route(syscall.RTM_ADD, network, runtime.iface, nil); err != nil {
				return fail(fmt.Errorf("route IPv6 default through WireGuard: %w", err))
			}
			state.ipv6DefaultAdded = true
		} else {
			if err := setIPv6Route(syscall.RTM_CHANGE, network, runtime.iface, nil); err != nil {
				return fail(fmt.Errorf("route IPv6 default through WireGuard: %w", err))
			}
			state.ipv6DefaultChanged = true
		}
	}
	return nil
}

func physicalInterfaceNetworks(tunnelInterface string) ([]*net.IPNet, []*net.IPNet, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, nil, err
	}
	var networks4, networks6 []*net.IPNet
	for _, iface := range interfaces {
		if iface.Name == tunnelInterface || iface.Flags&net.FlagUp == 0 ||
			iface.Flags&net.FlagLoopback != 0 || strings.HasPrefix(iface.Name, "utun") {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ipNet, ok := address.(*net.IPNet)
			if !ok {
				continue
			}
			if ip := ipNet.IP.To4(); ip != nil {
				_, bits := ipNet.Mask.Size()
				if bits == 32 {
					networks4 = append(networks4, &net.IPNet{
						IP: ip.Mask(ipNet.Mask), Mask: append(net.IPMask(nil), ipNet.Mask...),
					})
				}
				continue
			}
			ip := ipNet.IP.To16()
			_, bits := ipNet.Mask.Size()
			if ip != nil && bits == 128 {
				networks6 = append(networks6, &net.IPNet{
					IP: ip.Mask(ipNet.Mask), Mask: append(net.IPMask(nil), ipNet.Mask...),
				})
			}
		}
	}
	return networks4, networks6, nil
}

func shouldInstallTunnelNetwork(network *net.IPNet, localNetworks []*net.IPNet) bool {
	prefix, bits := network.Mask.Size()
	for _, local := range localNetworks {
		localPrefix, localBits := local.Mask.Size()
		if bits != localBits || localPrefix > prefix {
			continue
		}
		if local.Contains(network.IP) {
			return false
		}
	}
	return true
}

func (state *routeState) addEndpointBypass(endpoint net.IP) error {
	destination := endpoint.String()
	current, err := getRoute(destination)
	if err != nil {
		return fmt.Errorf("read route for WireGuard endpoint: %w", err)
	}
	physical := current
	if current.iface == state.iface {
		if state.originalDefault.iface == "" {
			state.originalDefault, err = getRoute("default")
			if err != nil || state.originalDefault.iface == state.iface {
				return fmt.Errorf("physical route for WireGuard endpoint unavailable")
			}
		}
		physical = state.originalDefault
	}
	if !physical.isUplink() {
		return errNoUplink
	}
	nextHop, err := routeNextHop(physical, destination)
	if err != nil {
		return fmt.Errorf("physical route for WireGuard endpoint unavailable: %w", err)
	}
	selector := []string{"-host", destination}
	addArgs := append([]string{"-n", "add"}, selector...)
	addArgs = append(addArgs, nextHop...)
	if err := runCommand("route", addArgs...); err == nil {
		state.managed = append(state.managed, managedRoute{
			deleteArgs: append([]string{"-n", "delete"}, selector...),
		})
		return nil
	}
	current, lookupErr := getRoute(destination)
	if lookupErr == nil && current.iface == physical.iface && current.gateway == physical.gateway && current.iface != state.iface {
		return nil
	}
	changeArgs := append([]string{"-n", "change"}, selector...)
	changeArgs = append(changeArgs, nextHop...)
	if err := runCommand("route", changeArgs...); err != nil {
		return fmt.Errorf("preserve physical route for WireGuard endpoint: %w", err)
	}
	managed := managedRoute{deleteArgs: append([]string{"-n", "delete"}, selector...)}
	if lookupErr == nil && current.destination != "default" && current.iface != state.iface {
		oldNextHop, nextHopErr := routeNextHop(current, destination)
		if nextHopErr == nil {
			managed.restoreArgs = append([]string{"-n", "change"}, selector...)
			managed.restoreArgs = append(managed.restoreArgs, oldNextHop...)
		}
	}
	state.managed = append(state.managed, managed)
	return nil
}

func (state *routeState) addAllowedNetwork(network *net.IPNet) error {
	prefix, _ := network.Mask.Size()
	ip := network.IP.To4()
	selector := ipv4RouteSelector(ip, prefix)
	addArgs := append([]string{"-n", "add"}, selector...)
	addArgs = append(addArgs, "-interface", state.iface)
	if err := runCommand("route", addArgs...); err == nil {
		state.managed = append(state.managed, managedRoute{
			deleteArgs: append([]string{"-n", "delete"}, selector...),
		})
		return nil
	}
	current, err := getRoute(ip.String())
	if err == nil && current.iface == state.iface {
		return nil
	}
	changeArgs := append([]string{"-n", "change"}, selector...)
	changeArgs = append(changeArgs, "-interface", state.iface)
	if err := runCommand("route", changeArgs...); err != nil {
		return fmt.Errorf("install AllowedIPs route: %w", err)
	}
	managed := managedRoute{deleteArgs: append([]string{"-n", "delete"}, selector...)}
	if current.iface != "" && current.destination != "default" && current.iface != state.iface {
		oldNextHop, nextHopErr := routeNextHop(current, ip.String())
		if nextHopErr == nil {
			managed.restoreArgs = append([]string{"-n", "change"}, selector...)
			managed.restoreArgs = append(managed.restoreArgs, oldNextHop...)
		}
	}
	state.managed = append(state.managed, managed)
	return nil
}

func (state *routeState) addIPv6EndpointBypass(endpoint net.IP) error {
	current, err := getIPv6Route(endpoint)
	if err != nil {
		return fmt.Errorf("read route for IPv6 WireGuard endpoint: %w", err)
	}
	if current == nil {
		return fmt.Errorf("physical route for IPv6 WireGuard endpoint unavailable")
	}
	if current.ifaceIndex == state.ifaceIndex {
		return fmt.Errorf("physical route for IPv6 WireGuard endpoint unavailable")
	}
	network := hostIPv6Network(endpoint)
	if err := setIPv6RouteInfo(syscall.RTM_ADD, network, current); err == nil {
		state.managed = append(state.managed, managedRoute{ipv6: &managedIPv6Route{
			network: network, gateway: current.gateway, ifaceIndex: current.ifaceIndex, flags: current.flags,
		}})
		return nil
	}
	existing, err := getIPv6Route(endpoint)
	if err == nil && existing != nil &&
		existing.network.String() == network.String() &&
		existing.ifaceIndex == current.ifaceIndex {
		return nil
	}
	if err := setIPv6RouteInfo(syscall.RTM_CHANGE, network, current); err != nil {
		return fmt.Errorf("preserve physical route for IPv6 WireGuard endpoint: %w", err)
	}
	state.managed = append(state.managed, managedRoute{ipv6: &managedIPv6Route{
		network: network, gateway: current.gateway, ifaceIndex: current.ifaceIndex, flags: current.flags,
		restore: current.network.String() == network.String() && current.ifaceIndex != state.ifaceIndex,
	}})
	return nil
}

func (state *routeState) addIPv6AllowedNetwork(network *net.IPNet) error {
	if err := setIPv6Route(syscall.RTM_ADD, network, state.iface, nil); err == nil {
		state.managed = append(state.managed, managedRoute{ipv6: &managedIPv6Route{
			network: network, ifaceIndex: state.ifaceIndex, flags: int(syscall.RTF_UP | syscall.RTF_STATIC),
		}})
		return nil
	}
	current, err := getIPv6Route(network.IP)
	if err == nil && current != nil && current.network.String() == network.String() &&
		current.ifaceIndex == state.ifaceIndex {
		return nil
	}
	if current == nil || err != nil || current.network.String() != network.String() {
		return fmt.Errorf("install IPv6 AllowedIPs route")
	}
	if err := setIPv6Route(syscall.RTM_CHANGE, network, state.iface, nil); err != nil {
		return fmt.Errorf("install IPv6 AllowedIPs route: %w", err)
	}
	state.managed = append(state.managed, managedRoute{ipv6: &managedIPv6Route{
		network: network, gateway: current.gateway, ifaceIndex: current.ifaceIndex, flags: current.flags,
		restore: true,
	}})
	return nil
}

// addUplinkScopedDefault adds a second default route that only counts for traffic already bound to the uplink. With it,
// answers to connections made to the uplink's own address go back that way, and not into the tunnel. Everything else,
// including what router mode forwards, keeps using the tunnel.
func (state *routeState) addUplinkScopedDefault() error {
	gateway := net.ParseIP(state.originalDefault.gateway).To4()
	if gateway == nil {
		return fmt.Errorf("no IPv4 gateway")
	}
	uplink, err := net.InterfaceByName(state.originalDefault.iface)
	if err != nil {
		return err
	}
	err = setScopedDefault(syscall.RTM_ADD, uplink, gateway)
	if err == syscall.EEXIST { // the system's own, which stays
		return nil
	}
	if err == nil {
		state.uplinkScoped, state.uplinkGateway = uplink, gateway
	}
	return err
}

// The route command of iOS 8 has no -ifscope.
func setScopedDefault(action int, iface *net.Interface, gateway net.IP) error {
	raw, err := scopedDefaultMessage(action, iface.Index, gateway).Marshal()
	if err != nil {
		return err
	}
	fd, err := syscall.Socket(syscall.AF_ROUTE, syscall.SOCK_RAW, syscall.AF_UNSPEC)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, raw)
	return err
}

func scopedDefaultMessage(action, ifaceIndex int, gateway net.IP) *route.RouteMessage {
	const rtfIfscope = 0x1000000
	var address [4]byte
	copy(address[:], gateway.To4())
	return &route.RouteMessage{
		Version: syscall.RTM_VERSION,
		Type:    action,
		Flags:   syscall.RTF_UP | syscall.RTF_GATEWAY | syscall.RTF_STATIC | rtfIfscope,
		Index:   ifaceIndex,
		ID:      uintptr(os.Getpid()),
		Seq:     int(atomic.AddInt32(&routeMessageSequence, 1)),
		Addrs:   []route.Addr{&route.Inet4Addr{}, &route.Inet4Addr{IP: address}, &route.Inet4Addr{}},
	}
}

func (state *routeState) cleanup() error {
	var failures []string
	if state.uplinkScoped != nil {
		// It is already gone when the interface lost its address.
		if err := setScopedDefault(syscall.RTM_DELETE, state.uplinkScoped, state.uplinkGateway); err != nil && err != syscall.ESRCH {
			failures = append(failures, fmt.Sprintf("remove %s default route: %v", state.uplinkScoped.Name, err))
		}
		state.uplinkScoped = nil
	}
	if state.defaultChanged {
		// When Wi-Fi drops or rejoins, the system replaces the route itself. The old one would break that.
		if current, err := getRoute("default"); err == nil && current.iface != state.iface {
			state.defaultChanged = false
		}
	}
	if state.defaultChanged {
		nextHop, err := routeNextHop(state.originalDefault, "default")
		if err == nil {
			args := append([]string{"-n", "change", "default"}, nextHop...)
			err = runCommand("route", args...)
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("restore default route: %v", err))
		} else {
			state.defaultChanged = false
		}
	}
	if state.ipv6DefaultChanged && state.originalIPv6Default != nil {
		if err := setIPv6RouteInfo(syscall.RTM_CHANGE, state.originalIPv6Default.network, state.originalIPv6Default); err != nil {
			failures = append(failures, fmt.Sprintf("restore IPv6 default route: %v", err))
		} else {
			state.ipv6DefaultChanged = false
		}
	}
	if state.ipv6DefaultAdded {
		network := &net.IPNet{IP: net.IPv6zero, Mask: net.CIDRMask(0, 128)}
		if err := setIPv6Route(syscall.RTM_DELETE, network, state.iface, nil); err != nil {
			failures = append(failures, fmt.Sprintf("remove IPv6 default route: %v", err))
		} else {
			state.ipv6DefaultAdded = false
		}
	}
	for i := len(state.managed) - 1; i >= 0; i-- {
		route := state.managed[i]
		if route.ipv6 != nil {
			action := syscall.RTM_DELETE
			if route.ipv6.restore {
				action = syscall.RTM_CHANGE
			}
			if err := setIPv6RouteInfo(action, route.ipv6.network, &ipv6RouteInfo{
				gateway: route.ipv6.gateway, ifaceIndex: route.ipv6.ifaceIndex, flags: route.ipv6.flags,
			}); err != nil {
				failures = append(failures, fmt.Sprintf("restore managed IPv6 route: %v", err))
			}
			continue
		}
		args := route.deleteArgs
		if len(route.restoreArgs) > 0 {
			args = route.restoreArgs
		}
		if err := runCommand("route", args...); err != nil {
			failures = append(failures, fmt.Sprintf("restore managed route: %v", err))
		}
	}
	state.managed = nil
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

var errNoUplink = fmt.Errorf("no network connection: no default route with a gateway")

// isUplink is false for a default route without a gateway. In router mode Ethernet has one, and it is the only
// default route while Wi-Fi is away.
func (info routeInfo) isUplink() bool {
	return info.destination != "default" || net.ParseIP(info.gateway) != nil
}

func getRoute(destination string) (routeInfo, error) {
	output, err := exec.Command("route", "-n", "get", destination).CombinedOutput()
	if err != nil {
		return routeInfo{}, fmt.Errorf("route query failed: %s", summarizeCommandOutput(output, err))
	}
	info := parseRouteInfo(string(output))
	if info.iface == "" {
		return routeInfo{}, fmt.Errorf("route query returned no interface")
	}
	return info, nil
}

func parseRouteInfo(output string) routeInfo {
	var info routeInfo
	for _, line := range strings.Split(output, "\n") {
		separator := strings.IndexByte(line, ':')
		if separator < 0 {
			continue
		}
		key := strings.TrimSpace(line[:separator])
		value := strings.TrimSpace(line[separator+1:])
		switch key {
		case "destination":
			info.destination = value
		case "gateway":
			info.gateway = value
		case "interface":
			info.iface = value
		}
	}
	return info
}

func routeNextHop(info routeInfo, destination string) ([]string, error) {
	if gateway := net.ParseIP(info.gateway); gateway != nil && gateway.String() != destination {
		return []string{info.gateway}, nil
	}
	if info.iface != "" {
		return []string{"-interface", info.iface}, nil
	}
	return nil, fmt.Errorf("no gateway or interface found")
}

func ipv4RouteSelector(ip net.IP, prefix int) []string {
	if prefix == 32 {
		return []string{"-host", ip.String()}
	}
	return []string{"-net", ip.String(), "-netmask", ipv4Netmask(prefix)}
}

var routeMessageSequence int32

func setIPv6Route(action int, network *net.IPNet, ifaceName string, gateway route.Addr) error {
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return err
	}
	if gateway == nil {
		gateway = &route.LinkAddr{Index: iface.Index}
	}
	prefix, _ := network.Mask.Size()
	flags := int(syscall.RTF_UP | syscall.RTF_STATIC)
	if prefix == 128 {
		flags |= int(syscall.RTF_HOST)
	}
	if _, ok := gateway.(*route.Inet6Addr); ok {
		flags |= int(syscall.RTF_GATEWAY)
	}
	return writeIPv6Route(action, network, gateway, iface.Index, flags)
}

func setIPv6RouteInfo(action int, network *net.IPNet, info *ipv6RouteInfo) error {
	if info == nil || info.gateway == nil || info.ifaceIndex == 0 {
		return fmt.Errorf("incomplete IPv6 route state")
	}
	prefix, _ := network.Mask.Size()
	flags := info.flags | int(syscall.RTF_UP|syscall.RTF_STATIC)
	if prefix == 128 {
		flags |= int(syscall.RTF_HOST)
	} else {
		flags &^= int(syscall.RTF_HOST)
	}
	return writeIPv6Route(action, network, info.gateway, info.ifaceIndex, flags)
}

func writeIPv6Route(action int, network *net.IPNet, gateway route.Addr, ifaceIndex, flags int) error {
	destination := network.IP.To16()
	if destination == nil || gateway == nil || ifaceIndex < 1 {
		return fmt.Errorf("invalid IPv6 route parameters")
	}
	var dst, mask [16]byte
	copy(dst[:], destination)
	copy(mask[:], network.Mask)
	message := &route.RouteMessage{
		Version: syscall.RTM_VERSION,
		Type:    action,
		Flags:   flags,
		Index:   ifaceIndex,
		ID:      uintptr(os.Getpid()),
		Seq:     int(atomic.AddInt32(&routeMessageSequence, 1)),
		Addrs: []route.Addr{
			&route.Inet6Addr{IP: dst},
			gateway,
			&route.Inet6Addr{IP: mask},
		},
	}
	raw, err := message.Marshal()
	if err != nil {
		return fmt.Errorf("encode IPv6 route: %w", err)
	}
	fd, err := syscall.Socket(syscall.AF_ROUTE, syscall.SOCK_RAW, syscall.AF_UNSPEC)
	if err != nil {
		return fmt.Errorf("open IPv6 routing socket: %w", err)
	}
	defer syscall.Close(fd)
	if _, err := syscall.Write(fd, raw); err != nil {
		return fmt.Errorf("write IPv6 route: %w", err)
	}
	routes, err := readIPv6Routes()
	if err != nil {
		return err
	}
	target := network.String()
	for _, current := range routes {
		if current.network.String() != target {
			continue
		}
		if action == syscall.RTM_DELETE {
			if current.ifaceIndex == ifaceIndex {
				return fmt.Errorf("IPv6 route remains after delete")
			}
			continue
		}
		if current.ifaceIndex == ifaceIndex {
			return nil
		}
	}
	if action == syscall.RTM_DELETE {
		return nil
	}
	return fmt.Errorf("IPv6 route was not installed on requested interface")
}

func readIPv6Routes() ([]ipv6RouteInfo, error) {
	raw, err := route.FetchRIB(syscall.AF_INET6, route.RIBTypeRoute, 0)
	if err != nil {
		return nil, fmt.Errorf("read IPv6 routes: %w", err)
	}
	messages, err := route.ParseRIB(route.RIBTypeRoute, raw)
	if err != nil {
		return nil, fmt.Errorf("parse IPv6 routes: %w", err)
	}
	var routes []ipv6RouteInfo
	for _, message := range messages {
		entry, ok := message.(*route.RouteMessage)
		if !ok || len(entry.Addrs) < 3 {
			continue
		}
		destination, ok := entry.Addrs[0].(*route.Inet6Addr)
		if !ok {
			continue
		}
		maskAddress, ok := entry.Addrs[2].(*route.Inet6Addr)
		if !ok {
			continue
		}
		mask := net.IPMask(append([]byte(nil), maskAddress.IP[:]...))
		_, bits := mask.Size()
		if bits != 128 {
			continue
		}
		ip := net.IP(append([]byte(nil), destination.IP[:]...))
		network := &net.IPNet{IP: ip.Mask(mask), Mask: mask}
		if _, ok := entry.Addrs[1].(*route.Inet6Addr); !ok {
			if _, ok := entry.Addrs[1].(*route.LinkAddr); !ok {
				continue
			}
		}
		ifaceIndex := entry.Index
		if link, ok := entry.Addrs[1].(*route.LinkAddr); ok && link.Index > 0 {
			ifaceIndex = link.Index
		}
		routes = append(routes, ipv6RouteInfo{
			network:    network,
			gateway:    entry.Addrs[1],
			ifaceIndex: ifaceIndex,
			flags:      entry.Flags,
		})
	}
	return routes, nil
}

func getIPv6Route(destination net.IP) (*ipv6RouteInfo, error) {
	routes, err := readIPv6Routes()
	if err != nil {
		return nil, err
	}
	var best *ipv6RouteInfo
	bestPrefix := -1
	for i := range routes {
		if !routes[i].network.Contains(destination) {
			continue
		}
		prefix, _ := routes[i].network.Mask.Size()
		if prefix > bestPrefix {
			best = &routes[i]
			bestPrefix = prefix
		}
	}
	return best, nil
}

func hostIPv6Network(ip net.IP) *net.IPNet {
	ipv6 := ip.To16()
	return &net.IPNet{IP: ipv6, Mask: net.CIDRMask(128, 128)}
}

func setUAPI(socket string, message []byte) error {
	connection, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return err
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if _, err := connection.Write(message); err != nil {
		return err
	}
	reader := bufio.NewReader(connection)
	var response strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		if line == "\n" || line == "\r\n" {
			break
		}
		response.WriteString(line)
	}
	result := strings.TrimSpace(response.String())
	if result != "errno=0" {
		return fmt.Errorf("UAPI response %q", result)
	}
	return nil
}

func configureAddresses(iface string, cfg *tunnelConfig) error {
	for _, address := range cfg.addresses {
		ip := address.ip
		var args []string
		if ipv4 := ip.To4(); ipv4 != nil {
			mask := ipv4Netmask(address.prefix)
			args = []string{iface, "inet", ipv4.String(), ipv4.String(), "netmask", mask, "up"}
		} else {
			args = []string{iface, "inet6", ip.String(), "prefixlen", strconv.Itoa(address.prefix), "up"}
		}
		if err := runCommand("ifconfig", args...); err != nil {
			return fmt.Errorf("configure tunnel address: %w", err)
		}
	}
	if cfg.mtu > 0 {
		if err := runCommand("ifconfig", iface, "mtu", strconv.Itoa(cfg.mtu), "up"); err != nil {
			return fmt.Errorf("configure tunnel MTU: %w", err)
		}
	}
	return nil
}

func removeAddresses(iface string, cfg *tunnelConfig) error {
	for _, address := range cfg.addresses {
		ip := address.ip
		args := []string{iface, "inet", ip.String(), "-alias"}
		if ip.To4() == nil {
			args = []string{iface, "inet6", ip.String(), "-alias"}
		}
		if err := runCommand("ifconfig", args...); err != nil {
			return fmt.Errorf("remove tunnel address: %w", err)
		}
	}
	return nil
}

func ipv4Netmask(prefix int) string {
	return "0x" + hex.EncodeToString(net.CIDRMask(prefix, 32))
}

func runCommand(name string, args ...string) error {
	command := exec.Command(name, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s: %w", name, summarizeCommandOutput(output, err), err)
	}
	return nil
}

func summarizeCommandOutput(output []byte, err error) string {
	text := strings.TrimSpace(string(output))
	if text == "" && err != nil {
		return err.Error()
	}
	if len(text) > 400 {
		text = text[:400]
	}
	return text
}
