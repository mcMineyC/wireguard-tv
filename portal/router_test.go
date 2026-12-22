package main

import (
	"errors"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRouterModeRestoresPreviousForwardingState(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-router-mode-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	statePath := filepath.Join(dir, "router.state")
	value := "0"
	router := &routerMode{
		statePath: statePath,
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
	if value != "1" || !router.Enabled() {
		t.Fatalf("enabled state = value %q, enabled %v", value, router.Enabled())
	}
	if got, err := ioutil.ReadFile(statePath); err != nil || string(got) != "0\n" {
		t.Fatalf("recovery state = %q; err = %v", got, err)
	}
	if err := router.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if value != "0" || router.Enabled() {
		t.Fatalf("disabled state = value %q, enabled %v", value, router.Enabled())
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("recovery state remains: %v", err)
	}
}

func TestRouterModeRecoversAfterUncleanExit(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-router-recovery-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	statePath := filepath.Join(dir, "router.state")
	if err := writeRouterJournal(statePath, "0"); err != nil {
		t.Fatal(err)
	}
	value := "1"
	router := &routerMode{
		statePath: statePath,
		setForwarding: func(next string) error {
			value = next
			return nil
		},
	}
	if err := router.Recover(); err != nil {
		t.Fatal(err)
	}
	if value != "0" || router.Enabled() {
		t.Fatalf("recovered state = value %q, enabled %v", value, router.Enabled())
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("recovery state remains: %v", err)
	}
}

func TestRouterModeIsRememberedAndOrdersItsSteps(t *testing.T) {
	var value string
	router := memoryRouter(t, &value)
	var steps []string
	step := func(name string) func(bool) error {
		return func(on bool) error {
			if on {
				name = "+" + strings.TrimLeft(name, "+-")
			} else {
				name = "-" + strings.TrimLeft(name, "+-")
			}
			steps = append(steps, name+value)
			return nil
		}
	}
	router.setNAT, router.setSharing = step("nat"), step("share")
	if err := router.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := router.SetDHCPWanted(false); err != nil {
		t.Fatal(err)
	}
	if err := router.Suspend(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(steps, " "); got != "+nat0 +share1 -share0 -nat0" {
		t.Fatalf("steps = %q", got)
	}
	again := newRouterMode(router.statePath, router.wantPath, "", "")
	if !again.Wanted() || again.DHCPWanted() || again.Enabled() {
		t.Fatalf("remembered wanted=%v dhcp=%v enabled=%v", again.Wanted(), again.DHCPWanted(), again.Enabled())
	}
	if err := router.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(router.wantPath); !os.IsNotExist(err) {
		t.Fatalf("router mode still remembered: %v", err)
	}
}

func TestRouterModeUndoesAFailedStart(t *testing.T) {
	var value string
	router := memoryRouter(t, &value)
	router.setSharing = func(on bool) error {
		if on {
			return errors.New("no helper")
		}
		return nil
	}
	if err := router.SetEnabled(true); err == nil {
		t.Fatal("start succeeded")
	}
	if value != "0" || router.Enabled() || router.Wanted() {
		t.Fatalf("left forwarding=%s enabled=%v wanted=%v", value, router.Enabled(), router.Wanted())
	}
}
