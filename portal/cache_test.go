package main

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadCachedConfig(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-cache-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "wireguard.conf")
	config, size, err := loadCachedConfig(path)
	if err != nil || config != nil || size != 0 {
		t.Fatalf("missing cache returned config=%t size=%d err=%v, want no config", config != nil, size, err)
	}

	key := "ERERERERERERERERERERERERERERERERERERERERERE="
	raw := []byte("[Interface]\nPrivateKey=" + key + "\n[Peer]\nPublicKey=" + key +
		"\nAllowedIPs=10.20.30.0/24\n")
	if err := ioutil.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	config, size, err = loadCachedConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config == nil {
		t.Fatal("loaded cache returned no config")
	}
	if size != len(raw) || len(config.peers) != 1 {
		t.Fatalf("loaded cache size/peer count = %d/%d, want %d bytes and one peer", size, len(config.peers), len(raw))
	}
}

func TestLoadCachedConfigDeletesInvalidCache(t *testing.T) {
	dir, err := ioutil.TempDir("", "wg-invalid-cache-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "wireguard.conf")
	if err := ioutil.WriteFile(path, []byte("[Interface]\nnot a config\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadCachedConfig(path); err == nil {
		t.Fatal("invalid cached config was accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid cached config still exists: %v", err)
	}
}
