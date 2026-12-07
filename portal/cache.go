package main

import (
	"fmt"
	"io/ioutil"
	"os"
)

func loadCachedConfig(path string) (*tunnelConfig, int, error) {
	raw, err := ioutil.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read cached config: %w", err)
	}
	config, err := parseConfig(raw)
	if err != nil {
		if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
			return nil, 0, fmt.Errorf("parse cached config: %v; delete failed: %w", err, removeErr)
		}
		return nil, 0, fmt.Errorf("parse cached config: %w", err)
	}
	return config, len(raw), nil
}
