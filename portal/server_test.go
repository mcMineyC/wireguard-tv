package main

import (
	"bytes"
	"errors"
	"image/png"
	"io/ioutil"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func testPortal(t *testing.T) (http.Handler, string) {
	t.Helper()
	dir, err := ioutil.TempDir("", "wg-portal-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	output := filepath.Join(dir, "stored", "wireguard.conf")
	handler, err := newPortalHandler("test-token", output, "web")
	if err != nil {
		t.Fatal(err)
	}
	return handler, output
}

func TestUploadStoresRawConfig(t *testing.T) {
	handler, output := testPortal(t)
	want := []byte("[Interface]\nPrivateKey = test-value\n")
	request := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(want))
	request.Host = "tv.local:8765"
	request.Header.Set("Origin", "http://tv.local:8765")
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	got, err := ioutil.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("saved config = %q, want exact raw body %q", got, want)
	}
	info, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := info.Mode().Perm(), os.FileMode(0600); got != want {
		t.Fatalf("saved config mode = %04o, want %04o", got, want)
	}
}

func TestUploadAppliesConfigAndReportsVerifiedConnection(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-apply-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "stored.conf")
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	config := []byte("[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key +
		"\nAllowedIPs=10.20.30.0/24\n")
	applyCalled := make(chan bool, 1)
	releaseApply := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseApply) }) }
	defer release()
	portal, err := newPortalHandlerWithApply("test-token", output, "web",
		func(cfg *tunnelConfig) error {
			applyCalled <- cfg.allows([]byte{10, 20, 30, 1})
			<-releaseApply
			return nil
		}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(config))
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()
	portal.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusAccepted, response.Body.String())
	}
	select {
	case allowed := <-applyCalled:
		if !allowed {
			t.Fatal("config apply callback did not receive parsed AllowedIPs")
		}
	case <-time.After(time.Second):
		t.Fatal("config apply callback did not receive parsed AllowedIPs")
	}
	if !bytes.Contains(response.Body.Bytes(), []byte(`"status":"connecting"`)) {
		t.Fatalf("response does not report connecting state: %s", response.Body.String())
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("config should not be cached before handshake: stat error = %v", err)
	}
	stateResponse := httptest.NewRecorder()
	stateRequest := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	stateRequest.Header.Set("Authorization", "Bearer test-token")
	portal.ServeHTTP(stateResponse, stateRequest)
	if stateResponse.Code != http.StatusOK || !bytes.Contains(stateResponse.Body.Bytes(), []byte(`"status":"connecting"`)) {
		t.Fatalf("state endpoint = %d %s", stateResponse.Code, stateResponse.Body.String())
	}
	duplicateRequest := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(config))
	duplicateRequest.Header.Set("Authorization", "Bearer test-token")
	duplicateResponse := httptest.NewRecorder()
	portal.ServeHTTP(duplicateResponse, duplicateRequest)
	if duplicateResponse.Code != http.StatusConflict {
		t.Fatalf("second upload status = %d, want %d", duplicateResponse.Code, http.StatusConflict)
	}
	release()
	waitForPortalStatus(t, portal, "connected")
	if got, err := ioutil.ReadFile(output); err != nil || !bytes.Equal(got, config) {
		t.Fatalf("verified config was not cached exactly: err=%v", err)
	}
}

func TestUploadHandshakeFailureIsReportedByLocalStatus(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-handshake-failure-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	config := []byte("[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key +
		"\nAllowedIPs=10.20.30.0/24\n")
	output := filepath.Join(dir, "stored.conf")
	if err := ioutil.WriteFile(output, []byte("old failed config"), 0600); err != nil {
		t.Fatal(err)
	}
	cleared := false
	portal, err := newPortalHandlerWithApply("test-token", output, "web",
		func(*tunnelConfig) error { return errors.New("no successful WireGuard handshake within 30s") },
		nil, func() error { cleared = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(config))
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()
	portal.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("upload status = %d, want %d", response.Code, http.StatusAccepted)
	}
	waitForPortalStatus(t, portal, "failed")
	if !cleared {
		t.Fatal("failed tunnel was not cleared")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("failed config remained cached: stat error = %v", err)
	}

	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	status := httptest.NewRecorder()
	handler.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/state", nil))
	if status.Code != http.StatusOK ||
		!bytes.Contains(status.Body.Bytes(), []byte(`"status":"failed"`)) ||
		!bytes.Contains(status.Body.Bytes(), []byte("no successful WireGuard handshake")) {
		t.Fatalf("local status does not report handshake failure: %s", status.Body.String())
	}
}

func TestResumeCachedConfigFailureKeepsConfig(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-resume-failure-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "stored.conf")
	if err := ioutil.WriteFile(output, []byte("cached config"), 0600); err != nil {
		t.Fatal(err)
	}
	cleared := false
	portal, err := newPortalHandlerWithApply("test-token", output, "web",
		func(*tunnelConfig) error { return errors.New("handshake timeout") },
		nil, func() error { cleared = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "connecting"})
	portal.resumeCachedConfig(&tunnelConfig{}, 12)
	if !cleared {
		t.Fatal("failed cached tunnel was not cleared")
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("saved config is gone: %v", err)
	}
	portal.stateMu.RLock()
	state := portal.state
	portal.stateMu.RUnlock()
	if state.Status != "stopped" || !state.Configured || state.Error != "handshake timeout" {
		t.Fatalf("state = %+v, want stopped with the saved config and the error", state)
	}
}

func waitForPortalStatus(t *testing.T, portal *portalHandler, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		portal.stateMu.RLock()
		got := portal.state.Status
		portal.stateMu.RUnlock()
		if got == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("portal status did not become %q", want)
}

func TestUploadRequiresPairingToken(t *testing.T) {
	handler, output := testPortal(t)
	request := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewBufferString("private config"))
	request.Header.Set("Authorization", "Bearer wrong-token")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("config should not be written, stat error = %v", err)
	}
}

func TestUploadRejectsForeignOrigin(t *testing.T) {
	handler, output := testPortal(t)
	request := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewBufferString("private config"))
	request.Host = "tv.local:8765"
	request.Header.Set("Origin", "http://attacker.example")
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("config should not be written, stat error = %v", err)
	}
}

func TestUploadRejectsOversizeBody(t *testing.T) {
	handler, output := testPortal(t)
	request := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(make([]byte, maxConfigBytes+1)))
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusRequestEntityTooLarge)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("config should not be written, stat error = %v", err)
	}
}

func TestPairingQRIsPNG(t *testing.T) {
	portal, err := newPortalHandlerWithApply("test-token", "", "web", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/pairing.png", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if response.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", response.Header().Get("Content-Type"))
	}
	if _, err := png.Decode(response.Body); err != nil {
		t.Fatalf("pairing QR is not a PNG: %v", err)
	}
}

func TestPortalDoesNotExposePairingQR(t *testing.T) {
	handler, _ := testPortal(t)
	request := httptest.NewRequest(http.MethodGet, "/pairing.png", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNotFound)
	}
}

func TestPortalStateRequiresPairingToken(t *testing.T) {
	portal, err := newPortalHandlerWithApply("test-token", "", "web", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	response := httptest.NewRecorder()
	portal.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated state status = %d, want %d", response.Code, http.StatusUnauthorized)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	request.Header.Set("Authorization", "Bearer test-token")
	response = httptest.NewRecorder()
	portal.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"status":"unconfigured"`)) {
		t.Fatalf("authenticated state = %d %s", response.Code, response.Body.String())
	}
}

func TestRouterModeRequiresConfigurationAndUsesLocalAPI(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-router-api-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	value := "0"
	router := &routerMode{
		statePath: filepath.Join(dir, "router.state"),
		getForwarding: func() (string, error) {
			return value, nil
		},
		setForwarding: func(next string) error {
			value = next
			return nil
		},
	}
	portal, err := newPortalHandlerWithRouter("test-token", "", "web", nil, nil, nil, router)
	if err != nil {
		t.Fatal(err)
	}
	remoteRequest := httptest.NewRequest(http.MethodPost, "/router", bytes.NewBufferString(`{"enabled":true}`))
	remoteResponse := httptest.NewRecorder()
	portal.ServeHTTP(remoteResponse, remoteRequest)
	if remoteResponse.Code != http.StatusNotFound || value != "0" {
		t.Fatalf("LAN router request = %d, forwarding = %s", remoteResponse.Code, value)
	}

	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	localRequest := httptest.NewRequest(http.MethodPost, "/router", bytes.NewBufferString(`{"enabled":true}`))
	localResponse := httptest.NewRecorder()
	handler.ServeHTTP(localResponse, localRequest)
	if localResponse.Code != http.StatusConflict || value != "0" {
		t.Fatalf("router request without a config = %d, forwarding = %s", localResponse.Code, value)
	}
	portal.setState(portalState{Configured: true, Status: "connected"})
	localRequest = httptest.NewRequest(http.MethodPost, "/router", bytes.NewBufferString(`{"enabled":true}`))
	localResponse = httptest.NewRecorder()
	handler.ServeHTTP(localResponse, localRequest)
	if localResponse.Code != http.StatusOK || value != "1" ||
		!bytes.Contains(localResponse.Body.Bytes(), []byte(`"router_enabled":true`)) {
		t.Fatalf("router enable = %d %s; forwarding = %s", localResponse.Code, localResponse.Body.String(), value)
	}
}

type testDHCPController struct {
	enabled   bool
	iface     string
	lastError string
	calls     []bool
}

func (dhcp *testDHCPController) Enabled() bool     { return dhcp.enabled }
func (dhcp *testDHCPController) Active() bool      { return dhcp.enabled }
func (dhcp *testDHCPController) Interface() string { return dhcp.iface }
func (dhcp *testDHCPController) Error() string     { return dhcp.lastError }
func (dhcp *testDHCPController) SetEnabled(enabled bool) error {
	dhcp.calls = append(dhcp.calls, enabled)
	dhcp.enabled = enabled
	return nil
}

func TestDHCPServerRequiresRouterAndStopsWhenRouterDisabled(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-dhcp-api-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	value := "0"
	router := &routerMode{
		statePath: filepath.Join(dir, "router.state"),
		getForwarding: func() (string, error) {
			return value, nil
		},
		setForwarding: func(next string) error {
			value = next
			return nil
		},
	}
	dhcp := &testDHCPController{iface: "en1"}
	portal, err := newPortalHandlerWithNetwork("test-token", "", "web", nil, nil, nil, router, dhcp)
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "connected"})
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	dhcpRequest := func(enabled bool) *httptest.ResponseRecorder {
		body := `{"enabled":false}`
		if enabled {
			body = `{"enabled":true}`
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/dhcp", bytes.NewBufferString(body)))
		return response
	}
	if response := dhcpRequest(true); response.Code != http.StatusConflict || dhcp.enabled {
		t.Fatalf("DHCP enabled without router mode: status=%d, enabled=%v", response.Code, dhcp.enabled)
	}
	if err := router.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if response := dhcpRequest(true); response.Code != http.StatusOK || !dhcp.enabled {
		t.Fatalf("DHCP enable response=%d %s, enabled=%v", response.Code, response.Body.String(), dhcp.enabled)
	}
	status := httptest.NewRecorder()
	handler.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/state", nil))
	if !bytes.Contains(status.Body.Bytes(), []byte(`"dhcp_enabled":true`)) ||
		!bytes.Contains(status.Body.Bytes(), []byte(`"dhcp_interface":"en1"`)) {
		t.Fatalf("DHCP state missing from status: %s", status.Body.String())
	}
	routerRequest := httptest.NewRecorder()
	handler.ServeHTTP(routerRequest, httptest.NewRequest(http.MethodPost, "/router", bytes.NewBufferString(`{"enabled":false}`)))
	if routerRequest.Code != http.StatusOK || router.Enabled() || dhcp.enabled {
		t.Fatalf("router disable response=%d %s, router=%v, DHCP=%v",
			routerRequest.Code, routerRequest.Body.String(), router.Enabled(), dhcp.enabled)
	}
	if len(dhcp.calls) != 2 || dhcp.calls[1] {
		t.Fatalf("DHCP calls = %v, want enable then disable", dhcp.calls)
	}
}

func TestLocalStatusReportsWireGuardPeerCounters(t *testing.T) {
	portal, err := newPortalHandlerWithApply("test-token", "", "web", nil,
		func() ([]peerStats, error) {
			return []peerStats{{RxBytes: 123, TxBytes: 456}}, nil
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/state", nil))
	if response.Code != http.StatusOK ||
		!bytes.Contains(response.Body.Bytes(), []byte(`"rx_bytes":123`)) ||
		!bytes.Contains(response.Body.Bytes(), []byte(`"tx_bytes":456`)) {
		t.Fatalf("status response = %d %s", response.Code, response.Body.String())
	}
}

func TestDeleteConfigRemovesSavedFileAndClearsTunnel(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-delete-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "wireguard.conf")
	if err := ioutil.WriteFile(output, []byte("config"), 0600); err != nil {
		t.Fatal(err)
	}
	cleared := false
	portal, err := newPortalHandlerWithApply("test-token", output, "web", nil, nil, func() error {
		cleared = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/config", nil))
	if response.Code != http.StatusNoContent || !cleared {
		t.Fatalf("delete response = %d; clear called = %v", response.Code, cleared)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("saved config still exists: %v", err)
	}
}

func TestStopTunnelPreservesSavedConfig(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-stop-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "wireguard.conf")
	config := []byte("verified config")
	if err := ioutil.WriteFile(output, config, 0600); err != nil {
		t.Fatal(err)
	}
	value := "0"
	router := &routerMode{
		statePath: filepath.Join(dir, "router.state"),
		getForwarding: func() (string, error) {
			return value, nil
		},
		setForwarding: func(next string) error {
			value = next
			return nil
		},
	}
	if err := router.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	cleared := false
	portal, err := newPortalHandlerWithRouter("test-token", output, "web", nil, nil, func() error {
		cleared = true
		return nil
	}, router)
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "connected"})
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/tunnel/stop", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || !cleared {
		t.Fatalf("stop response = %d; clear called = %v", response.Code, cleared)
	}
	if value != "0" || router.Enabled() {
		t.Fatalf("router mode remained active: forwarding = %s, enabled = %v", value, router.Enabled())
	}
	if !router.Wanted() {
		t.Fatal("stopping the tunnel forgot router mode")
	}
	if got, err := ioutil.ReadFile(output); err != nil || !bytes.Equal(got, config) {
		t.Fatalf("saved config changed: err=%v contents=%q", err, got)
	}
	portal.stateMu.RLock()
	state := portal.state
	portal.stateMu.RUnlock()
	if !state.Configured || state.Status != "stopped" {
		t.Fatalf("state = %+v, want saved config and stopped tunnel", state)
	}
}

func TestStartTunnelAppliesSavedConfiguration(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-start-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "wireguard.conf")
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	config := []byte("[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key +
		"\nAllowedIPs=10.20.30.0/24\n")
	if err := saveConfig(output, config); err != nil {
		t.Fatal(err)
	}
	applied := make(chan bool, 1)
	portal, err := newPortalHandlerWithApply("test-token", output, "web",
		func(cfg *tunnelConfig) error {
			applied <- cfg.allows([]byte{10, 20, 30, 1})
			return nil
		}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "stopped"})
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tunnel/start", nil))
	if response.Code != http.StatusAccepted ||
		!bytes.Contains(response.Body.Bytes(), []byte(`"status":"connecting"`)) {
		t.Fatalf("start response = %d %s", response.Code, response.Body.String())
	}
	select {
	case allowed := <-applied:
		if !allowed {
			t.Fatal("saved config was not applied to tunnel")
		}
	case <-time.After(time.Second):
		t.Fatal("saved config apply did not start")
	}
	waitForPortalStatus(t, portal, "connected")
	if got, err := ioutil.ReadFile(output); err != nil || !bytes.Equal(got, config) {
		t.Fatalf("start changed saved config: err=%v contents=%q", err, got)
	}
}

func TestRestartTunnelReappliesConfigAndRestoresRouterMode(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-portal-restart-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "wireguard.conf")
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	config := []byte("[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key +
		"\nAllowedIPs=192.168.40.0/24\n")
	if err := saveConfig(output, config); err != nil {
		t.Fatal(err)
	}
	value := "0"
	router := &routerMode{
		statePath: filepath.Join(dir, "router.state"),
		getForwarding: func() (string, error) {
			return value, nil
		},
		setForwarding: func(next string) error {
			value = next
			return nil
		},
	}
	if err := router.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	cleared := false
	applied := make(chan bool, 1)
	portal, err := newPortalHandlerWithRouter("test-token", output, "web",
		func(cfg *tunnelConfig) error {
			applied <- cfg.allows(net.IPv4(192, 168, 40, 1).To4())
			return nil
		}, nil, func() error {
			cleared = true
			return nil
		}, router)
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "connected"})
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tunnel/restart", nil))
	if response.Code != http.StatusAccepted {
		t.Fatalf("restart status = %d: %s", response.Code, response.Body.String())
	}
	select {
	case allowed := <-applied:
		if !allowed {
			t.Fatal("restart did not apply configured AllowedIPs")
		}
	case <-time.After(time.Second):
		t.Fatal("restart did not reapply configuration")
	}
	waitForPortalStatus(t, portal, "connected")
	if !cleared || value != "1" || !router.Enabled() {
		t.Fatalf("restart state: cleared=%v forwarding=%s router=%v", cleared, value, router.Enabled())
	}
	if got, err := ioutil.ReadFile(output); err != nil || !bytes.Equal(got, config) {
		t.Fatalf("restart changed saved config: err=%v contents=%q", err, got)
	}
}

func TestStartTunnelRequiresSavedConfiguration(t *testing.T) {
	portal, err := newPortalHandlerWithApply("test-token", "", "web",
		func(*tunnelConfig) error { return nil }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "stopped"})
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tunnel/start", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("start without cached config status = %d, want conflict", response.Code)
	}
}

func memoryRouter(t *testing.T, forwarding *string) *routerMode {
	t.Helper()
	dir, err := ioutil.TempDir("", "wg-memory-router-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	*forwarding = "0"
	return &routerMode{
		statePath:     filepath.Join(dir, "state"),
		wantPath:      filepath.Join(dir, "want"),
		getForwarding: func() (string, error) { return *forwarding, nil },
		setForwarding: func(next string) error { *forwarding = next; return nil },
	}
}

func TestRouterModeKeepsTryingAndStartsDHCP(t *testing.T) {
	var forwarding string
	router := memoryRouter(t, &forwarding)
	router.wanted = true
	dhcp := &testDHCPController{}
	attempts := 0
	portal, err := newPortalHandlerWithNetwork("test-token", "", "web", func(*tunnelConfig) error {
		if forwarding != "1" {
			t.Error("router mode must be up before the tunnel connects")
		}
		if dhcp.enabled {
			t.Error("DHCP started before the tunnel connected")
		}
		if attempts++; attempts < 3 {
			return errors.New("no route")
		}
		return nil
	}, nil, func() error { return nil }, router, dhcp)
	if err != nil {
		t.Fatal(err)
	}
	portal.retryDelay = time.Millisecond
	portal.setState(portalState{Configured: true, Status: "connecting"})
	portal.resumeCachedConfig(&tunnelConfig{}, 1)
	if attempts != 3 || portal.state.Status != "connected" || portal.state.Error != "" || !dhcp.enabled {
		t.Fatalf("attempts=%d state=%+v dhcp=%v", attempts, portal.state, dhcp.enabled)
	}
}

func TestStopEndsRouterModeRetries(t *testing.T) {
	var forwarding string
	router := memoryRouter(t, &forwarding)
	router.wanted = true
	portal, err := newPortalHandlerWithNetwork("test-token", "", "web",
		func(*tunnelConfig) error { return errors.New("no route") }, nil, func() error { return nil }, router, &testDHCPController{})
	if err != nil {
		t.Fatal(err)
	}
	portal.retryDelay = time.Millisecond
	handler, err := newPairingHandler("http://192.0.2.1:8765/#token=test-token", portal)
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "connecting"})
	ended := make(chan struct{})
	go func() { portal.resumeCachedConfig(&tunnelConfig{}, 1); close(ended) }()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/tunnel/stop", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", response.Code, response.Body.String())
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("still trying after stop")
	}
	if router.Enabled() || !router.Wanted() || portal.state.Status != "stopped" {
		t.Fatalf("enabled=%v wanted=%v state=%+v", router.Enabled(), router.Wanted(), portal.state)
	}
}

func TestLostDefaultRouteReconnects(t *testing.T) {
	var forwarding string
	router := memoryRouter(t, &forwarding)
	if err := router.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	dir, err := ioutil.TempDir("", "wg-reconnect-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	output := filepath.Join(dir, "wireguard.conf")
	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	if err := saveConfig(output, []byte("[Interface]\nPrivateKey="+key+"\n[Peer]\nPublicKey="+key+"\nAllowedIPs=0.0.0.0/0\n")); err != nil {
		t.Fatal(err)
	}
	applied := make(chan bool, 1)
	portal, err := newPortalHandlerWithNetwork("test-token", output, "web",
		func(*tunnelConfig) error { applied <- true; return nil }, nil, func() error { return nil }, router, &testDHCPController{})
	if err != nil {
		t.Fatal(err)
	}
	portal.setState(portalState{Configured: true, Status: "connected"})
	portal.reconnectIfBroken(func() bool { return true })
	if len(applied) != 0 {
		t.Fatal("reconnected although the route is intact")
	}
	portal.reconnectIfBroken(func() bool { return false })
	select {
	case <-applied:
	case <-time.After(time.Second):
		t.Fatal("did not reconnect")
	}
	waitForPortalStatus(t, portal, "connected")
}
