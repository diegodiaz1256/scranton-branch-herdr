package connect

import (
	"errors"
	"fmt"
	"net"
)

// PeerUnder refuses a connection whose process is not root() or one of its
// descendants: the agent's CLI and what it runs (git, ssh), never another
// agent that found the socket. root 0: nothing is running, refused.
func PeerUnder(root func() int) func(net.Conn) error {
	return func(c net.Conn) error {
		uc, ok := c.(*net.UnixConn)
		if !ok {
			return errors.New("not a unix socket")
		}
		pid, err := peerPid(uc)
		if err != nil {
			return err
		}
		top := root()
		if top <= 0 {
			return errors.New("the agent is not running")
		}
		for p, n := pid, 0; p > 1 && n < 64; n++ {
			if p == top {
				return nil
			}
			if p, err = parentPid(p); err != nil {
				return err
			}
		}
		return fmt.Errorf("process %d is not the agent's", pid)
	}
}
