package main

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// wireguard-go is built with 1700-byte packet buffers (see build-armv7.sh), 32 bytes of which are its header and tag.
// It drops larger packets.
const maxTunnelMTU = 1668

type tunnelConfig struct {
	privateKey string
	listenPort uint16
	fwMark     uint32
	addresses  []interfaceAddress
	mtu        int
	dns        []string // IPv4 servers, offered to Ethernet clients; the Apple TV itself does not use them
	peers      []peerConfig
}

type interfaceAddress struct {
	ip     net.IP
	prefix int
}

type peerConfig struct {
	publicKey    string
	presharedKey string
	endpoint     string
	allowedIPs   []*net.IPNet
	keepalive    uint16
}

func parseConfig(raw []byte) (*tunnelConfig, error) {
	cfg := &tunnelConfig{}
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	section := ""
	var peer *peerConfig
	seen := make(map[string]bool)
	lineNumber := 0

	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if i := strings.IndexAny(line, "#;"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			switch strings.ToLower(strings.TrimSpace(line[1 : len(line)-1])) {
			case "interface":
				if section != "" {
					return nil, configError(lineNumber, "duplicate [Interface] section")
				}
				section = "interface"
			case "peer":
				if section == "" {
					return nil, configError(lineNumber, "[Peer] before [Interface]")
				}
				seen = make(map[string]bool)
				peer = &peerConfig{}
				cfg.peers = append(cfg.peers, *peer)
				peer = &cfg.peers[len(cfg.peers)-1]
				section = "peer"
			default:
				return nil, configError(lineNumber, "unknown section")
			}
			continue
		}
		if section == "" {
			return nil, configError(lineNumber, "setting before section")
		}
		separator := strings.IndexByte(line, '=')
		if separator < 0 {
			return nil, configError(lineNumber, "expected Key = Value")
		}
		key := strings.ToLower(strings.TrimSpace(line[:separator]))
		value := strings.TrimSpace(line[separator+1:])
		identity := section + ":" + key
		if key != "address" && key != "dns" && seen[identity] {
			return nil, configError(lineNumber, "duplicate setting "+key)
		}
		seen[identity] = true

		var err error
		if section == "interface" {
			err = parseInterfaceSetting(cfg, key, value)
		} else {
			err = parsePeerSetting(peer, key, value)
		}
		if err != nil {
			return nil, configError(lineNumber, err.Error())
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	if section == "" || cfg.privateKey == "" {
		return nil, fmt.Errorf("config requires [Interface] PrivateKey")
	}
	if len(cfg.peers) == 0 {
		return nil, fmt.Errorf("config requires at least one [Peer]")
	}
	for i := range cfg.peers {
		if cfg.peers[i].publicKey == "" {
			return nil, fmt.Errorf("peer %d requires PublicKey", i+1)
		}
		if len(cfg.peers[i].allowedIPs) == 0 {
			return nil, fmt.Errorf("peer %d requires AllowedIPs", i+1)
		}
	}
	return cfg, nil
}

func parseInterfaceSetting(cfg *tunnelConfig, key, value string) error {
	switch key {
	case "privatekey":
		encoded, err := parseKey(value)
		if err != nil {
			return fmt.Errorf("invalid PrivateKey")
		}
		cfg.privateKey = encoded
	case "listenport":
		value, err := strconv.ParseUint(value, 10, 16)
		if err != nil {
			return fmt.Errorf("invalid ListenPort")
		}
		cfg.listenPort = uint16(value)
	case "fwmark":
		value, err := strconv.ParseUint(value, 0, 32)
		if err != nil {
			return fmt.Errorf("invalid FwMark")
		}
		cfg.fwMark = uint32(value)
	case "address":
		for _, address := range strings.Split(value, ",") {
			ip, network, err := net.ParseCIDR(strings.TrimSpace(address))
			if err != nil {
				return fmt.Errorf("invalid Address")
			}
			prefix, _ := network.Mask.Size()
			cfg.addresses = append(cfg.addresses, interfaceAddress{ip: ip, prefix: prefix})
		}
	case "mtu":
		mtu, err := strconv.Atoi(value)
		if err != nil || mtu < 576 || mtu > 65535 {
			return fmt.Errorf("invalid MTU")
		}
		if mtu > maxTunnelMTU {
			mtu = maxTunnelMTU
		}
		cfg.mtu = mtu
	case "dns":
		// Other entries are search domains or IPv6 servers.
		for _, server := range strings.Split(value, ",") {
			if ip := net.ParseIP(strings.TrimSpace(server)).To4(); ip != nil {
				cfg.dns = append(cfg.dns, ip.String())
			}
		}
	case "table", "saveconfig":
	case "preup", "postup", "predown", "postdown":
		return fmt.Errorf("command hooks are not supported")
	default:
		return fmt.Errorf("unsupported Interface setting %q", key)
	}
	return nil
}

func parsePeerSetting(peer *peerConfig, key, value string) error {
	switch key {
	case "publickey":
		encoded, err := parseKey(value)
		if err != nil {
			return fmt.Errorf("invalid PublicKey")
		}
		peer.publicKey = encoded
	case "presharedkey":
		encoded, err := parseKey(value)
		if err != nil {
			return fmt.Errorf("invalid PresharedKey")
		}
		peer.presharedKey = encoded
	case "endpoint":
		host, port, err := net.SplitHostPort(value)
		if err != nil || host == "" {
			return fmt.Errorf("invalid Endpoint")
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return fmt.Errorf("invalid Endpoint port")
		}
		peer.endpoint = value
	case "allowedips":
		for _, cidr := range strings.Split(value, ",") {
			_, network, err := net.ParseCIDR(strings.TrimSpace(cidr))
			if err != nil {
				return fmt.Errorf("invalid AllowedIPs")
			}
			peer.allowedIPs = append(peer.allowedIPs, network)
		}
	case "persistentkeepalive":
		if strings.EqualFold(value, "off") {
			peer.keepalive = 0
			return nil
		}
		interval, err := strconv.ParseUint(value, 10, 16)
		if err != nil {
			return fmt.Errorf("invalid PersistentKeepalive")
		}
		peer.keepalive = uint16(interval)
	default:
		return fmt.Errorf("unsupported Peer setting %q", key)
	}
	return nil
}

func parseKey(value string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(key) != 32 {
		return "", fmt.Errorf("key must be base64-encoded 32 bytes")
	}
	return hex.EncodeToString(key), nil
}

func configError(line int, message string) error {
	return fmt.Errorf("config line %d: %s", line, message)
}

func (cfg *tunnelConfig) allows(ip net.IP) bool {
	for _, peer := range cfg.peers {
		for _, network := range peer.allowedIPs {
			if network.Contains(ip) {
				return true
			}
		}
	}
	return false
}

func (cfg *tunnelConfig) uapi() []byte {
	var out strings.Builder
	fmt.Fprintf(&out, "set=1\nprivate_key=%s\nlisten_port=%d\nfwmark=%d\nreplace_peers=true\n",
		cfg.privateKey, cfg.listenPort, cfg.fwMark)
	for _, peer := range cfg.peers {
		fmt.Fprintf(&out, "public_key=%s\nreplace_allowed_ips=true\n", peer.publicKey)
		if peer.presharedKey != "" {
			fmt.Fprintf(&out, "preshared_key=%s\n", peer.presharedKey)
		}
		if peer.endpoint != "" {
			fmt.Fprintf(&out, "endpoint=%s\n", peer.endpoint)
		}
		fmt.Fprintf(&out, "persistent_keepalive_interval=%d\n", peer.keepalive)
		for _, network := range peer.allowedIPs {
			prefix, _ := network.Mask.Size()
			fmt.Fprintf(&out, "allowed_ip=%s/%d\n", network.IP, prefix)
		}
	}
	out.WriteString("\n")
	return []byte(out.String())
}

func (cfg *tunnelConfig) uapiForHandshake() []byte {
	probe := *cfg
	probe.peers = append([]peerConfig(nil), cfg.peers...)
	for i := range probe.peers {
		probe.peers[i].keepalive = 1
	}
	return probe.uapi()
}

func (cfg *tunnelConfig) uapiWithoutKeepalives() []byte {
	var out strings.Builder
	out.WriteString("set=1\n")
	for _, peer := range cfg.peers {
		fmt.Fprintf(&out, "public_key=%s\npersistent_keepalive_interval=0\n", peer.publicKey)
	}
	out.WriteString("\n")
	return []byte(out.String())
}
