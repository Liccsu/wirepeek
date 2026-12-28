package transport

import "github.com/Liccsu/wirepeek/internal/jlink"

var ErrJLinkRetryConfirmation = jlink.ErrRetryConfirmation

// JLinkRetryWarning carries the identity of the DLL that issued the
// warning. Only its original diagnostic travels over the desktop bridge.
type JLinkRetryWarning struct {
	Err     error
	Library string
}

func (w *JLinkRetryWarning) Error() string { return w.Err.Error() }
func (w *JLinkRetryWarning) Unwrap() error { return w.Err }

// Only the display label goes over the desktop bridge. DLL paths must never
// come from a profile, remote client or workspace import.
type JLinkRuntimeInfo struct {
	Name  string `json:"name"`
	Error string `json:"error,omitempty"`
}
