package main

import (
	"io/ioutil"
	"os"
	"path/filepath"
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

func TestRouterModeChangesRoutesAroundForwarding(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-router-routes-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	value := "0"
	var calls []string
	router := &routerMode{
		statePath: filepath.Join(dir, "router.state"),
		getForwarding: func() (string, error) {
			calls = append(calls, "read")
			return value, nil
		},
		setForwarding: func(next string) error {
			calls = append(calls, "forward:"+next)
			value = next
			return nil
		},
		setRoutes: func(enabled bool) error {
			calls = append(calls, "routes:"+map[bool]string{true: "router", false: "normal"}[enabled])
			return nil
		},
	}
	if err := router.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := router.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"routes:router", "read", "forward:1",
		"forward:0", "routes:normal",
	}
	if len(calls) != len(want) {
		t.Fatalf("router calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("router calls = %v, want %v", calls, want)
		}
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
