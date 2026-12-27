//go:build !linux

package app

import (
	"errors"
	"net"
)

func controlPeer(*net.UnixConn, uint32) bool { return false }

func openControlSocket(string, string) (*privateListener, error) {
	return nil, errors.New("SkyFeed administration requires Linux peer credentials")
}
