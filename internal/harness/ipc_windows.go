package harness

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func pipeIdentity(dir string) (string, string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid := user.User.Sid.String()
	key := sha256.Sum256([]byte(sid + "\x00" + dir))
	return fmt.Sprintf(`\\.\pipe\wirepeek-%x`, key[:16]), sid, nil
}

func listenLocal(dir string) (net.Listener, error) {
	name, sid, err := pipeIdentity(dir)
	if err != nil {
		return nil, err
	}
	// Protected DACL. go-winio also rejects remote pipe clients.
	return winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")", InputBufferSize: 65536, OutputBufferSize: 65536})
}

func dialLocal(ctx context.Context, dir string) (net.Conn, error) {
	name, sid, err := pipeIdentity(dir)
	if err != nil {
		return nil, err
	}
	c, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := verifyServer(c, sid); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}

// A different local account must not impersonate the desktop by creating
// the well-known pipe name before the real listener starts.
func verifyServer(c net.Conn, sid string) (err error) {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(c.(interface{ Fd() uintptr }).Fd()), &pid); err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(h)) }()
	var token windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, token.Close()) }()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	if user.User.Sid.String() != sid {
		return fmt.Errorf("MCP desktop owner mismatch")
	}
	return nil
}
