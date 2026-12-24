package transport

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSerialDeviceReservation(t *testing.T) {
	// No real driver calls. Use two aliases of a character device to exercise stat.
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink("/dev/null", alias); err != nil {
		t.Fatal(err)
	}
	never := func(Config) (serialPort, error) { t.Fatal("second driver entered"); return nil, nil }
	busy := func() {
		t.Helper()
		if _, err := claimSerial(Config{Port: alias}, never); !errors.Is(err, ErrSerialOwned) {
			t.Fatal(err)
		}
	}
	cfg := Config{Port: "/dev/null"}
	failed := errors.New("setup failed")
	if _, err := claimSerial(cfg, func(Config) (serialPort, error) { busy(); return nil, failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	raw := &delayedPort{started: make(chan struct{}), release: make(chan struct{})}
	p, err := claimSerial(cfg, func(Config) (serialPort, error) { return raw, nil })
	if err != nil {
		t.Fatal(err)
	}
	protected := protectSerial(p)
	go protected.Write([]byte("in flight"))
	<-raw.started
	if err := protected.Close(); err == nil {
		t.Error("reported release while writing")
	}
	busy()
	close(raw.release)
	select {
	case <-protected.done:
	case <-time.After(2 * time.Second):
		t.Fatal("driver not retired")
	}
	if raw.closes.Load() != 1 {
		t.Fatal("unexpected closes")
	}
	swapped := &setupTestPort{}
	if _, err := claimSerial(Config{Port: alias}, func(Config) (serialPort, error) {
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/dev/zero", alias); err != nil {
			t.Fatal(err)
		}
		return swapped, nil
	}); !errors.Is(err, ErrSerialIdentity) || swapped.closed != 1 {
		t.Fatal("changed device", err, swapped.closed)
	}
	if _, err := claimSerial(cfg, func(Config) (serialPort, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatal("leaked reservation", err)
	}
}
