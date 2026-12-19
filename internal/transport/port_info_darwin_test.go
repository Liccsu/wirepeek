package transport

import (
	"context"
	"testing"
)

// No device enumeration or subprocess is needed to check these paths.
func TestMacRegistryUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readMacRegistry(ctx); err == nil {
		t.Fatal("canceled query ran")
	}
	macRegistryBusy <- struct{}{}
	defer func() { <-macRegistryBusy }()
	if portMetadata([]string{"/dev/cu.fixture"}) != nil {
		t.Fatal("busy query returned a description")
	}
}
