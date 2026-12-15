//go:build !linux && !darwin

package connect

import (
	"errors"
	"net"
)

func peerPid(*net.UnixConn) (int, error) { return 0, errors.New("peer check not supported here") }
func parentPid(int) (int, error)         { return 0, errors.New("peer check not supported here") }
