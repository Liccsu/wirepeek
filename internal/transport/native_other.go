//go:build !windows || !amd64

package transport

import (
	"context"
	"errors"
)

func JLinkInfo() JLinkRuntimeInfo { return JLinkRuntimeInfo{} }

func openNative(context.Context, Config) (Link, error) {
	return nil, errors.New("J-Link 直连目前仅支持 Windows x64，请选择其他 RTT 连接方式")
}
