package engine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestSerialIdentityStopsAutomaticRetry(t *testing.T) {
	var calls atomic.Int32
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("temporary driver failure")
		}
		return nil, transport.ErrSerialIdentity
	})
	defer e.Close()
	if err := e.Connect(flashConfig()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "changed adapter", func() bool { return strings.Contains(e.Poll(0).Status.Error, "SERIAL_IDENTITY") })
	if s := e.Poll(0).Status; s.State != "DISCONNECTED" || s.RetryAt != 0 || calls.Load() != 2 {
		t.Fatalf("unsafe retry after identity mismatch: %+v", s)
	}
}
