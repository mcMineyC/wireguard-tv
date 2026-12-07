package main

import (
	"fmt"
	"io/ioutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

const ipForwardingSysctl = "net.inet.ip.forwarding"

type routerMode struct {
	mu            sync.Mutex
	statePath     string
	enabled       bool
	original      string
	getForwarding func() (string, error)
	setForwarding func(string) error
	setRoutes     func(bool) error
}

func newRouterMode(statePath string) *routerMode {
	return &routerMode{
		statePath:     statePath,
		getForwarding: readIPv4Forwarding,
		setForwarding: writeIPv4Forwarding,
	}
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

func (router *routerMode) Recover() error {
	router.mu.Lock()
	defer router.mu.Unlock()
	return router.recoverLocked()
}

func (router *routerMode) recoverLocked() error {
	original, err := router.readJournal()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := router.setForwarding(original); err != nil {
		return fmt.Errorf("recover IPv4 forwarding: %w", err)
	}
	if err := os.Remove(router.statePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove router-mode recovery state: %w", err)
	}
	router.enabled = false
	router.original = ""
	return nil
}

func (router *routerMode) SetEnabled(enabled bool) error {
	router.mu.Lock()
	defer router.mu.Unlock()
	if enabled {
		if router.enabled {
			return nil
		}
		if router.setRoutes != nil {
			if err := router.setRoutes(true); err != nil {
				return fmt.Errorf("preserve Wi-Fi default route: %w", err)
			}
		}
		original, err := router.getForwarding()
		if err != nil {
			if router.setRoutes != nil {
				if routeErr := router.setRoutes(false); routeErr != nil {
					return fmt.Errorf("%v; restore tunnel routes: %w", err, routeErr)
				}
			}
			return err
		}
		if err := writeRouterJournal(router.statePath, original); err != nil {
			if router.setRoutes != nil {
				if routeErr := router.setRoutes(false); routeErr != nil {
					return fmt.Errorf("save router-mode recovery state: %v; restore tunnel routes: %w", err, routeErr)
				}
			}
			return fmt.Errorf("save router-mode recovery state: %w", err)
		}
		if err := router.setForwarding("1"); err != nil {
			removeErr := os.Remove(router.statePath)
			var routeErr error
			if router.setRoutes != nil {
				routeErr = router.setRoutes(false)
			}
			if routeErr != nil {
				return fmt.Errorf("%v; restore tunnel routes: %w", err, routeErr)
			}
			if removeErr != nil && !os.IsNotExist(removeErr) {
				return fmt.Errorf("%v; remove recovery state: %w", err, removeErr)
			}
			return err
		}
		router.original = original
		router.enabled = true
		return nil
	}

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
	if router.setRoutes != nil {
		if err := router.setRoutes(false); err != nil {
			return fmt.Errorf("restore tunnel routes: %w", err)
		}
	}
	if err := os.Remove(router.statePath); err != nil && !os.IsNotExist(err) {
		router.enabled = false
		router.original = ""
		return fmt.Errorf("remove router-mode recovery state: %w", err)
	}
	router.enabled = false
	router.original = ""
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
