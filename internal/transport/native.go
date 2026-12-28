package transport

import "github.com/Liccsu/wirepeek/internal/jlink"

var ErrJLinkRetryConfirmation = jlink.ErrRetryConfirmation

// Only the display label goes over the desktop bridge. DLL paths must never
// come from a profile, remote client or workspace import.
type JLinkRuntimeInfo struct {
	Name  string `json:"name"`
	Error string `json:"error,omitempty"`
}
