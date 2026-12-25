package app

import (
	"context"
	"errors"
	"sync"

	"github.com/Liccsu/wirepeek/internal/update"
	"github.com/egoist/mygo"
)

type desktopUpdates struct {
	mu      sync.Mutex
	client  *update.Client
	pending update.Release
}

var errUpdateBusy = errors.New("更新服务不可用或正在忙，请稍后重试。")

func (t *Terminal) CheckForUpdates(ctx context.Context) (update.Release, error) {
	u := &t.updates
	if u.client == nil || !u.mu.TryLock() {
		return update.Release{}, errUpdateBusy
	}
	defer u.mu.Unlock()
	u.pending = update.Release{}
	current, err := t.version()
	if err != nil {
		return update.Release{}, err
	}
	u.pending, err = u.client.Check(ctx, current)
	return u.pending, err
}

// Bind the action to the last release checked in this process. The web view
// cannot supply an artifact URL, digest, executable path or command.
func (t *Terminal) InstallUpdate(ctx context.Context, version string) error {
	u := &t.updates
	if u.client == nil || !u.mu.TryLock() {
		return errUpdateBusy
	}
	defer u.mu.Unlock()
	if !u.pending.Installable || u.pending.Latest != version {
		return errors.New("请重新检查更新。")
	}
	r := u.pending
	u.pending = update.Release{}
	return u.client.Install(ctx, r)
}

func (t *Terminal) OpenProjectLink(link string) error {
	switch link {
	case "email":
		return mygo.Shell.OpenExternal("mailto:me@liccsu.com")
	case "repository":
		return mygo.Shell.OpenExternal(update.Repository)
	case "releases":
		return mygo.Shell.OpenExternal(update.Repository + "/releases")
	case "usb-driver":
		return mygo.Shell.OpenExternal("https://zadig.akeo.ie/")
	}
	return errors.New("未知的项目链接")
}
