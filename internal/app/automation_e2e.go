//go:build e2e

package app

import (
	"context"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/plugins/automation"
)

type DesktopFixture struct{}

func (DesktopFixture) Resize(ctx context.Context, width, height int) {
	mygo.CallerWindow(ctx).SetSize(width, height)
}

func init() { mygo.Bind(DesktopFixture{}) }
