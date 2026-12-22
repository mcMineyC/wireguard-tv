package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const maxConfigBytes = 1024 * 1024

type portalHandler struct {
	token      string
	outputPath string
	webDir     string
	apply      func(*tunnelConfig) error
	stats      func() ([]peerStats, error)
	clear      func() error
	router     *routerMode
	dhcp       dhcpController
	opMu       sync.Mutex
	busy       bool
	stateMu    sync.RWMutex
	state      portalState
	handler    http.Handler
	retryDelay time.Duration
}

type portalState struct {
	Configured bool   `json:"configured"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

type portalStatus struct {
	portalState
	Peers         []peerStats `json:"peers"`
	RouterEnabled bool        `json:"router_enabled"`
	DHCPEnabled   bool        `json:"dhcp_enabled"`
	DHCPActive    bool        `json:"dhcp_active"` // running, which needs a connected cable
	DHCPInterface string      `json:"dhcp_interface"`
	DHCPError     string      `json:"dhcp_error,omitempty"`
}

func newPortalHandler(token, outputPath, webDir string) (http.Handler, error) {
	return newPortalHandlerWithApply(token, outputPath, webDir, nil, nil, nil)
}

func newPortalHandlerWithApply(token, outputPath, webDir string, apply func(*tunnelConfig) error, stats func() ([]peerStats, error), clear func() error) (*portalHandler, error) {
	return newPortalHandlerWithRouter(token, outputPath, webDir, apply, stats, clear, nil)
}

func newPortalHandlerWithRouter(token, outputPath, webDir string, apply func(*tunnelConfig) error, stats func() ([]peerStats, error), clear func() error, router *routerMode) (*portalHandler, error) {
	return newPortalHandlerWithNetwork(token, outputPath, webDir, apply, stats, clear, router, nil)
}

func newPortalHandlerWithNetwork(token, outputPath, webDir string, apply func(*tunnelConfig) error, stats func() ([]peerStats, error), clear func() error, router *routerMode, dhcp dhcpController) (*portalHandler, error) {
	portal := &portalHandler{
		token:      token,
		outputPath: outputPath,
		webDir:     webDir,
		apply:      apply,
		stats:      stats,
		clear:      clear,
		router:     router,
		dhcp:       dhcp,
		state:      portalState{Status: "unconfigured"},
		retryDelay: 5 * time.Second,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", portal.uploadConfig)
	mux.HandleFunc("/api/state", portal.writeAuthenticatedStatus)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	portal.handler = mux
	return portal, nil
}

func (p *portalHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.handler.ServeHTTP(w, r)
}

func newPairingHandler(pairingURL string, portal *portalHandler) (http.Handler, error) {
	qrPNG, err := qrcode.Encode(pairingURL, qrcode.Medium, 360)
	if err != nil {
		return nil, fmt.Errorf("encode pairing QR: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/state", portal.writeStatus)
	mux.HandleFunc("/config", portal.deleteConfig)
	mux.HandleFunc("/tunnel/start", portal.startTunnel)
	mux.HandleFunc("/tunnel/stop", portal.stopTunnel)
	mux.HandleFunc("/tunnel/restart", portal.restartTunnel)
	mux.HandleFunc("/router", portal.setRouterMode)
	mux.HandleFunc("/dhcp", portal.setDHCPMode)
	mux.HandleFunc("/pairing.png", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(qrPNG)
	})
	return mux, nil
}

func (p *portalHandler) uploadConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !p.validOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if !p.validToken(r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigBytes)
	defer r.Body.Close()
	config, err := ioutil.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "configuration too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	if len(strings.TrimSpace(string(config))) == 0 || strings.IndexByte(string(config), 0) >= 0 {
		http.Error(w, "configuration is empty or contains NUL bytes", http.StatusBadRequest)
		return
	}
	if p.apply != nil {
		parsed, err := parseConfig(config)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !p.beginApply() {
			http.Error(w, "another configuration is still connecting", http.StatusConflict)
			return
		}
		go p.applyUploadedConfig(parsed, config)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(struct {
			Status string `json:"status"`
			Bytes  int    `json:"bytes"`
		}{Status: "connecting", Bytes: len(config)})
		return
	}
	if err := saveConfig(p.outputPath, config); err != nil {
		http.Error(w, "could not save configuration", http.StatusInternalServerError)
		return
	}
	p.setState(portalState{Configured: true, Status: "saved"})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Status string `json:"status"`
		Bytes  int    `json:"bytes"`
	}{Status: "saved", Bytes: len(config)})
}

func (p *portalHandler) beginApply() bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if p.busy || p.state.Status == "connecting" {
		return false
	}
	p.state = portalState{Status: "connecting"}
	return true
}

func (p *portalHandler) applyUploadedConfig(cfg *tunnelConfig, raw []byte) {
	p.opMu.Lock()
	defer p.opMu.Unlock()
	// Off until the new config is saved: the clients get its DNS servers.
	if p.dhcp != nil {
		if err := p.dhcp.SetEnabled(false); err != nil {
			p.failUploadedConfig(fmt.Errorf("disable DHCP server before applying config: %w", err))
			return
		}
	}
	p.resumeRouter()
	if err := p.apply(cfg); err != nil {
		p.failUploadedConfig(err)
		return
	}
	if err := saveConfig(p.outputPath, raw); err != nil {
		failure := "could not save configuration: " + err.Error()
		if p.clear != nil {
			if clearErr := p.clear(); clearErr != nil {
				failure += "; clear tunnel: " + clearErr.Error()
			}
		}
		if removeErr := p.discardCachedConfig(); removeErr != nil {
			failure += "; delete cached config: " + removeErr.Error()
		}
		p.setState(portalState{Status: "failed", Error: failure})
		log.Printf("save applied config failed: %v", err)
		return
	}
	p.resumeDHCP()
	p.setState(portalState{Configured: true, Status: "connected"})
	log.Printf("config applied and WireGuard handshake verified (%d bytes)", len(raw))
}

func (p *portalHandler) failUploadedConfig(err error) {
	failure := err.Error()
	if p.dhcp != nil {
		if dhcpErr := p.dhcp.SetEnabled(false); dhcpErr != nil {
			failure += "; disable DHCP server: " + dhcpErr.Error()
		}
	}
	if p.router != nil {
		if routerErr := p.router.SetEnabled(false); routerErr != nil {
			failure += "; disable router mode: " + routerErr.Error()
		}
	}
	if p.clear != nil {
		if clearErr := p.clear(); clearErr != nil {
			failure += "; clear tunnel: " + clearErr.Error()
		}
	}
	if removeErr := p.discardCachedConfig(); removeErr != nil {
		failure += "; delete cached config: " + removeErr.Error()
	}
	p.setState(portalState{Status: "failed", Error: failure})
	log.Printf("config apply failed: %v", err)
}

func (p *portalHandler) setState(state portalState) {
	p.stateMu.Lock()
	p.state = state
	p.stateMu.Unlock()
}

func (p *portalHandler) writeAuthenticatedStatus(w http.ResponseWriter, r *http.Request) {
	if !p.validOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if !p.validToken(r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	p.writeStatus(w, r)
}

func (p *portalHandler) writeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p.stateMu.RLock()
	state := p.state
	p.stateMu.RUnlock()
	result := portalStatus{portalState: state}
	if p.router != nil {
		result.RouterEnabled = p.router.Wanted()
	}
	if p.dhcp != nil {
		result.DHCPEnabled = p.dhcp.Enabled()
		result.DHCPActive = p.dhcp.Active()
		result.DHCPInterface = p.dhcp.Interface()
		result.DHCPError = p.dhcp.Error()
	}
	if p.stats != nil {
		peers, err := p.stats()
		if err != nil {
			if result.Error == "" {
				result.Error = err.Error()
			}
		} else {
			result.Peers = peers
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
}

func (p *portalHandler) deleteConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.Lock()
	if p.busy || p.state.Status == "connecting" {
		p.stateMu.Unlock()
		http.Error(w, "configuration is still connecting", http.StatusConflict)
		return
	}
	p.busy = true
	p.stateMu.Unlock()
	defer func() {
		p.stateMu.Lock()
		p.busy = false
		p.stateMu.Unlock()
	}()
	if p.dhcp != nil {
		if err := p.dhcp.SetEnabled(false); err != nil {
			http.Error(w, "could not disable DHCP server: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if p.router != nil {
		if err := p.router.SetEnabled(false); err != nil {
			http.Error(w, "could not disable router mode: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := os.Remove(p.outputPath); err != nil && !os.IsNotExist(err) {
		http.Error(w, "could not delete saved configuration", http.StatusInternalServerError)
		return
	}
	if p.clear != nil {
		if err := p.clear(); err != nil {
			p.setState(portalState{Status: "failed", Error: err.Error()})
			http.Error(w, "could not clear WireGuard configuration: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	p.setState(portalState{Status: "unconfigured"})
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (p *portalHandler) startTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.apply == nil {
		http.Error(w, "tunnel control unavailable", http.StatusNotImplemented)
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.Lock()
	if p.busy || p.state.Status != "stopped" {
		p.stateMu.Unlock()
		http.Error(w, "no stopped tunnel with saved configuration to start", http.StatusConflict)
		return
	}
	p.busy = true
	p.stateMu.Unlock()
	defer func() {
		p.stateMu.Lock()
		p.busy = false
		p.stateMu.Unlock()
	}()
	cfg, size, err := loadCachedConfig(p.outputPath)
	if err != nil {
		p.setState(portalState{Status: "failed", Error: err.Error()})
		http.Error(w, "could not load saved configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if cfg == nil {
		p.setState(portalState{Status: "unconfigured"})
		http.Error(w, "no saved configuration to start", http.StatusConflict)
		return
	}
	p.setState(portalState{Configured: true, Status: "connecting"})
	go p.resumeCachedConfig(cfg, size)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(struct {
		Status string `json:"status"`
	}{Status: "connecting"})
}

func (p *portalHandler) stopTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.clear == nil {
		http.Error(w, "tunnel control unavailable", http.StatusNotImplemented)
		return
	}
	if p.cancelRetry() {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.Lock()
	if p.busy || p.state.Status == "connecting" {
		p.stateMu.Unlock()
		http.Error(w, "configuration is still connecting", http.StatusConflict)
		return
	}
	if p.state.Status != "connected" && p.state.Status != "stopped" {
		p.stateMu.Unlock()
		http.Error(w, "no connected tunnel to stop", http.StatusConflict)
		return
	}
	p.busy = true
	p.stateMu.Unlock()
	defer func() {
		p.stateMu.Lock()
		p.busy = false
		p.stateMu.Unlock()
	}()
	if err := p.suspendSharing(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := p.clear(); err != nil {
		http.Error(w, "could not stop WireGuard tunnel: "+err.Error(), http.StatusInternalServerError)
		return
	}
	p.setState(portalState{Configured: true, Status: "stopped"})
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (p *portalHandler) restartTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.apply == nil || p.clear == nil {
		http.Error(w, "tunnel control unavailable", http.StatusNotImplemented)
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.Lock()
	if p.busy || p.state.Status != "connected" {
		p.stateMu.Unlock()
		http.Error(w, "no connected tunnel to restart", http.StatusConflict)
		return
	}
	p.busy = true
	p.stateMu.Unlock()
	defer func() {
		p.stateMu.Lock()
		p.busy = false
		p.stateMu.Unlock()
	}()
	cfg, size, err := loadCachedConfig(p.outputPath)
	if err != nil {
		http.Error(w, "could not load saved configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if cfg == nil {
		http.Error(w, "no saved configuration to restart", http.StatusConflict)
		return
	}
	if err := p.clear(); err != nil {
		p.setState(portalState{Configured: true, Status: "failed", Error: err.Error()})
		http.Error(w, "could not reset WireGuard routes: "+err.Error(), http.StatusInternalServerError)
		return
	}
	p.setState(portalState{Configured: true, Status: "connecting"})
	go p.resumeCachedConfig(cfg, size)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(struct {
		Status string `json:"status"`
	}{Status: "connecting"})
}

func (p *portalHandler) setRouterMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.router == nil {
		http.Error(w, "router mode unavailable", http.StatusNotImplemented)
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Enabled == nil {
		http.Error(w, "request must contain an enabled boolean", http.StatusBadRequest)
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.Lock()
	if p.busy || p.state.Status == "connecting" {
		p.stateMu.Unlock()
		http.Error(w, "configuration is still connecting", http.StatusConflict)
		return
	}
	if *request.Enabled && p.state.Status != "connected" && p.state.Status != "stopped" {
		p.stateMu.Unlock()
		http.Error(w, "router mode requires a saved WireGuard configuration", http.StatusConflict)
		return
	}
	p.busy = true
	connected := p.state.Status == "connected"
	p.stateMu.Unlock()
	defer func() {
		p.stateMu.Lock()
		p.busy = false
		p.stateMu.Unlock()
	}()
	if !*request.Enabled && p.dhcp != nil {
		if err := p.dhcp.SetEnabled(false); err != nil {
			http.Error(w, "could not disable DHCP server: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := p.router.SetEnabled(*request.Enabled); err != nil {
		http.Error(w, "could not change router mode: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if connected {
		p.resumeDHCP()
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Enabled bool `json:"router_enabled"`
	}{Enabled: p.router.Wanted()})
}

func (p *portalHandler) setDHCPMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.dhcp == nil {
		http.Error(w, "DHCP server control unavailable", http.StatusNotImplemented)
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Enabled == nil {
		http.Error(w, "request must contain an enabled boolean", http.StatusBadRequest)
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.Lock()
	if p.busy || p.state.Status == "connecting" {
		p.stateMu.Unlock()
		http.Error(w, "configuration is still connecting", http.StatusConflict)
		return
	}
	if *request.Enabled && (p.state.Status != "connected" || p.router == nil || !p.router.Enabled()) {
		p.stateMu.Unlock()
		http.Error(w, "DHCP server requires a verified connection and router mode", http.StatusConflict)
		return
	}
	p.busy = true
	p.stateMu.Unlock()
	defer func() {
		p.stateMu.Lock()
		p.busy = false
		p.stateMu.Unlock()
	}()
	if err := p.dhcp.SetEnabled(*request.Enabled); err != nil {
		http.Error(w, "could not change DHCP server: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if p.router != nil && p.router.Wanted() {
		if err := p.router.SetDHCPWanted(*request.Enabled); err != nil {
			log.Printf("%v", err)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Enabled bool `json:"dhcp_enabled"`
	}{Enabled: p.dhcp.Enabled()})
}

func (p *portalHandler) discardCachedConfig() error {
	if err := os.Remove(p.outputPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// resumeRouter puts a remembered router mode into effect. Without it the tunnel still works for the Apple TV.
func (p *portalHandler) resumeRouter() {
	if p.router == nil {
		return
	}
	if err := p.router.Resume(); err != nil {
		log.Printf("resume router mode: %v", err)
	}
}

func (p *portalHandler) resumeDHCP() {
	if p.dhcp == nil || p.router == nil || !p.router.Enabled() || !p.router.DHCPWanted() {
		return
	}
	if err := p.dhcp.SetEnabled(true); err != nil {
		log.Printf("start DHCP server: %v", err)
	}
}

// suspendSharing turns DHCP and router mode off. The next start of the tunnel brings them back.
func (p *portalHandler) suspendSharing() error {
	if p.dhcp != nil {
		if err := p.dhcp.SetEnabled(false); err != nil {
			return fmt.Errorf("could not disable DHCP server: %w", err)
		}
	}
	if p.router != nil {
		if err := p.router.Suspend(); err != nil {
			return fmt.Errorf("could not disable router mode: %w", err)
		}
	}
	return nil
}

// cancelRetry stops the endless attempts of router mode. The running attempt notices and cleans up.
func (p *portalHandler) cancelRetry() bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if p.busy || p.state.Status != "connecting" || !p.state.Configured || p.router == nil || !p.router.Wanted() {
		return false
	}
	p.state = portalState{Configured: true, Status: "stopped"}
	return true
}

// changeConnecting replaces the state, unless the user stopped the tunnel in the meantime.
func (p *portalHandler) changeConnecting(next portalState) bool {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	if p.state.Status != "connecting" {
		return false
	}
	p.state = next
	return true
}

// resumeCachedConfig connects with the saved config; the caller has set the state to "connecting". The config
// stays saved when that fails, because the network may only be down. Router mode keeps trying: nobody may be
// near the Apple TV when Wi-Fi or the server comes back.
func (p *portalHandler) resumeCachedConfig(cfg *tunnelConfig, size int) {
	for p.tryCachedConfig(cfg, size) {
		time.Sleep(p.retryDelay)
	}
}

func (p *portalHandler) tryCachedConfig(cfg *tunnelConfig, size int) (again bool) {
	p.opMu.Lock()
	defer p.opMu.Unlock()
	undo := func() {
		if p.clear != nil {
			if err := p.clear(); err != nil {
				log.Printf("clear tunnel: %v", err)
			}
		}
		if err := p.suspendSharing(); err != nil {
			log.Printf("%v", err)
		}
	}
	if !p.changeConnecting(portalState{Configured: true, Status: "connecting", Error: p.lastError()}) {
		undo()
		return false
	}
	p.resumeRouter()
	if err := p.apply(cfg); err != nil {
		log.Printf("resume cached config (%d bytes) failed: %v", size, err)
		if p.router != nil && p.router.Wanted() {
			if p.changeConnecting(portalState{Configured: true, Status: "connecting", Error: err.Error()}) {
				return true
			}
			undo()
			return false
		}
		undo()
		p.changeConnecting(portalState{Configured: true, Status: "stopped", Error: err.Error()})
		return false
	}
	p.resumeDHCP()
	if !p.changeConnecting(portalState{Configured: true, Status: "connected"}) {
		undo()
		return false
	}
	log.Printf("resumed cached config (%d bytes); WireGuard handshake verified", size)
	return false
}

func (p *portalHandler) lastError() string {
	p.stateMu.RLock()
	defer p.stateMu.RUnlock()
	return p.state.Error
}

// reconnectIfBroken connects again when router mode is on and the tunnel lost its routes.
func (p *portalHandler) reconnectIfBroken(intact func() bool) {
	if p.router == nil || !p.router.Enabled() || p.apply == nil || p.clear == nil {
		return
	}
	p.opMu.Lock()
	defer p.opMu.Unlock()
	p.stateMu.RLock()
	connected := p.state.Status == "connected" && !p.busy
	p.stateMu.RUnlock()
	if !connected || intact() {
		return
	}
	cfg, size, err := loadCachedConfig(p.outputPath)
	if err != nil || cfg == nil {
		return
	}
	log.Printf("the default route left the tunnel; connecting again")
	// The first call reports the routes that are already gone; the second one clears the rest.
	if err := p.clear(); err != nil {
		if err := p.clear(); err != nil {
			log.Printf("clear tunnel: %v", err)
		}
	}
	p.setState(portalState{Configured: true, Status: "connecting"})
	go p.resumeCachedConfig(cfg, size)
}

func (p *portalHandler) validToken(header string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got := strings.TrimPrefix(header, prefix)
	if len(got) != len(p.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(p.token)) == 1
}

func (p *portalHandler) validOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return origin == "" || origin == "http://"+r.Host
}

func saveConfig(path string, config []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := ioutil.TempFile(dir, ".wireguard-upload-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(config); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}
