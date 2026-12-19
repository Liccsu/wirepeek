package transport

import (
	"context"
	"io"
	"os/exec"
	"time"
)

// Don't queue registry processes when multiple windows refresh together.
var macRegistryBusy = make(chan struct{}, 1)

func portMetadata(names []string) map[string]PortInfo {
	if len(names) == 0 {
		return nil
	}
	select {
	case macRegistryBusy <- struct{}{}:
		defer func() { <-macRegistryBusy }()
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	data, err := readMacRegistry(ctx)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	return macPortDetails(data, names)
}

func readMacRegistry(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-a", "-r", "-c", "IOUSBHostDevice", "-l")
	cmd.Env = []string{"LC_ALL=C"}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Also interrupt ReadAll if a pipe remains open after the child exits.
	stop := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stop()
	data, err := io.ReadAll(io.LimitReader(stdout, macRegistryLimit+1))
	if err != nil || len(data) > macRegistryLimit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errRegistry
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return data, nil
}
