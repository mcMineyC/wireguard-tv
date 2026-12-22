package main

import (
	"fmt"
	"io/ioutil"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const ipForwardingSysctl = "net.inet.ip.forwarding"

// Contents of the file that remembers router mode across restarts. The app only looks whether it exists.
const (
	routerWanted           = "on"
	routerWantedWithNoDHCP = "on nodhcp"
)

// routerMode shares the tunnel with Ethernet clients: IPv4 forwarding, NAT onto the tunnel, and a helper that
// keeps Wi-Fi joined and gives Ethernet its address. `wanted` is the user's choice and is remembered;
// `enabled` says whether it is in effect now (it is suspended while the tunnel is stopped).
type routerMode struct {
	mu            sync.Mutex
	statePath     string // journal of the forwarding value to restore
	wantPath      string // remembers `wanted`; empty: only in memory
	enabled       bool
	wanted        bool
	noDHCP        bool
	original      string
	getForwarding func() (string, error)
	setForwarding func(string) error
	setNAT        func(bool) error // may be nil
	setSharing    func(bool) error // may be nil
}

func newRouterMode(statePath, wantPath, gatewayScript, helper string) *routerMode {
	router := &routerMode{
		statePath:     statePath,
		wantPath:      wantPath,
		getForwarding: readIPv4Forwarding,
		setForwarding: writeIPv4Forwarding,
		setNAT:        func(on bool) error { return runGatewayScript(gatewayScript, on) },
		setSharing:    (&shareHelper{path: helper}).set,
	}
	if data, err := ioutil.ReadFile(wantPath); err == nil {
		router.wanted = true
		router.noDHCP = strings.TrimSpace(string(data)) == routerWantedWithNoDHCP
	}
	return router
}

func runGatewayScript(path string, on bool) error {
	action := "stop"
	if on {
		action = "start"
	}
	output, err := exec.Command("sh", path, action).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %s", path, action, summarizeCommandOutput(output, err))
	}
	return nil
}

func readIPv4Forwarding() (string, error) {
	output, err := exec.Command("sysctl", "-n", ipForwardingSysctl).Output()
	if err != nil {
		return "", fmt.Errorf("read IPv4 forwarding state: %w", err)
	}
	value := strings.TrimSpace(string(output))
	if value != "0" && value != "1" {
		return "", fmt.Errorf("unexpected IPv4 forwarding state %q", value)
	}
	return value, nil
}

func writeIPv4Forwarding(value string) error {
	output, err := exec.Command("sysctl", "-w", ipForwardingSysctl+"="+value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set IPv4 forwarding to %s: %s: %w", value, strings.TrimSpace(string(output)), err)
	}
	return nil
}

func (router *routerMode) Enabled() bool {
	router.mu.Lock()
	defer router.mu.Unlock()
	return router.enabled
}

func (router *routerMode) Wanted() bool {
	router.mu.Lock()
	defer router.mu.Unlock()
	return router.wanted
}

func (router *routerMode) DHCPWanted() bool {
	router.mu.Lock()
	defer router.mu.Unlock()
	return router.wanted && !router.noDHCP
}

func (router *routerMode) SetDHCPWanted(wanted bool) error {
	router.mu.Lock()
	defer router.mu.Unlock()
	router.noDHCP = !wanted
	return router.remember()
}

// Recover undoes what a portal that was killed left behind.
func (router *routerMode) Recover() error {
	router.mu.Lock()
	defer router.mu.Unlock()
	if _, err := router.readJournal(); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return router.stop()
}

// SetEnabled is the user's switch: it changes router mode now and remembers the choice.
func (router *routerMode) SetEnabled(enabled bool) error {
	router.mu.Lock()
	defer router.mu.Unlock()
	if enabled {
		// Remember first: the app must stop turning Wi-Fi off before Ethernet is touched.
		before := router.wanted
		router.wanted = true
		if err := router.remember(); err != nil {
			router.wanted = before
			return err
		}
		if err := router.start(); err != nil {
			router.wanted = before
			if forgetErr := router.remember(); forgetErr != nil {
				log.Printf("forget router mode: %v", forgetErr)
			}
			return err
		}
		return nil
	}
	if err := router.stop(); err != nil {
		return err
	}
	router.wanted = false
	router.noDHCP = false
	return router.remember()
}

// Resume puts a remembered router mode into effect.
func (router *routerMode) Resume() error {
	router.mu.Lock()
	defer router.mu.Unlock()
	if !router.wanted {
		return nil
	}
	return router.start()
}

// Suspend turns router mode off but remembers that it is wanted.
func (router *routerMode) Suspend() error {
	router.mu.Lock()
	defer router.mu.Unlock()
	return router.stop()
}

func (router *routerMode) remember() error {
	if router.wantPath == "" {
		return nil
	}
	if !router.wanted {
		if err := os.Remove(router.wantPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("forget router mode: %w", err)
		}
		return nil
	}
	value := routerWanted
	if router.noDHCP {
		value = routerWantedWithNoDHCP
	}
	if err := ioutil.WriteFile(router.wantPath, []byte(value+"\n"), 0644); err != nil {
		return fmt.Errorf("remember router mode: %w", err)
	}
	return nil
}

func (router *routerMode) start() error {
	if router.enabled {
		return nil
	}
	original, err := router.getForwarding()
	if err != nil {
		return err
	}
	if err := writeRouterJournal(router.statePath, original); err != nil {
		return fmt.Errorf("save router-mode recovery state: %w", err)
	}
	router.original = original
	router.enabled = true
	fail := func(err error) error {
		if stopErr := router.stop(); stopErr != nil {
			return fmt.Errorf("%v; undo router mode: %w", err, stopErr)
		}
		return err
	}
	// NAT and its filter come before forwarding, so that no client packet leaves outside the tunnel.
	if router.setNAT != nil {
		if err := router.setNAT(true); err != nil {
			return fail(err)
		}
	}
	if err := router.setForwarding("1"); err != nil {
		return fail(err)
	}
	if router.setSharing != nil {
		if err := router.setSharing(true); err != nil {
			return fail(err)
		}
	}
	return nil
}

func (router *routerMode) stop() error {
	original := router.original
	if !router.enabled {
		var err error
		original, err = router.readJournal()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if err := router.setForwarding(original); err != nil {
		return fmt.Errorf("restore IPv4 forwarding: %w", err)
	}
	var failures []string
	if router.setSharing != nil {
		if err := router.setSharing(false); err != nil {
			failures = append(failures, err.Error())
		}
	}
	if router.setNAT != nil {
		if err := router.setNAT(false); err != nil {
			failures = append(failures, err.Error())
		}
	}
	router.enabled = false
	router.original = ""
	if err := os.Remove(router.statePath); err != nil && !os.IsNotExist(err) {
		failures = append(failures, fmt.Sprintf("remove router-mode recovery state: %v", err))
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

func (router *routerMode) readJournal() (string, error) {
	data, err := ioutil.ReadFile(router.statePath)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(data))
	if value != "0" && value != "1" {
		return "", fmt.Errorf("invalid router-mode recovery state %q", value)
	}
	return value, nil
}

func writeRouterJournal(path, value string) error {
	if value != "0" && value != "1" {
		return fmt.Errorf("invalid IPv4 forwarding state %q", value)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := ioutil.TempFile(dir, ".router-state-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write([]byte(value + "\n")); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

// shareHelper runs wg-share-helper, and starts it again if it ends by itself.
type shareHelper struct {
	path string
	stop chan struct{}
	done chan struct{}
}

func (helper *shareHelper) set(on bool) error {
	if on {
		if helper.stop != nil {
			return nil
		}
		if _, err := os.Stat(helper.path); err != nil {
			return fmt.Errorf("network helper: %w", err)
		}
		helper.stop = make(chan struct{})
		helper.done = make(chan struct{})
		go helper.run(helper.stop, helper.done)
		return nil
	}
	if helper.stop == nil {
		// Not ours to stop: only undo what an earlier one left behind.
		output, err := exec.Command(helper.path, "restore").CombinedOutput()
		if err != nil {
			return fmt.Errorf("restore Ethernet: %s", summarizeCommandOutput(output, err))
		}
		return nil
	}
	close(helper.stop)
	<-helper.done
	helper.stop = nil
	return nil
}

func (helper *shareHelper) run(stop, done chan struct{}) {
	defer close(done)
	superviseProcess(stop, func() (*exec.Cmd, error) { return exec.Command(helper.path), nil }, func(err error) {
		log.Printf("network helper ended: %v", err)
	})
}

// superviseProcess keeps the command running until stop is closed. After an exit it waits before the next start.
func superviseProcess(stop <-chan struct{}, command func() (*exec.Cmd, error), failed func(error)) {
	for {
		cmd, err := command()
		if err == nil {
			cmd.Stdout = log.Writer()
			cmd.Stderr = log.Writer()
			err = cmd.Start()
		}
		if err == nil {
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			select {
			case <-stop:
				stopProcess(cmd, exited)
				return
			case err = <-exited:
				if err == nil {
					err = fmt.Errorf("exited")
				}
			}
		}
		failed(err)
		select {
		case <-stop:
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func stopProcess(cmd *exec.Cmd, exited <-chan error) {
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(4 * time.Second):
		_ = cmd.Process.Kill()
		<-exited
	}
}
