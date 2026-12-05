// Package peercred reads which process is at the other end of a unix socket.
package peercred

import (
	"errors"
	"net"
)

// PID returns the process that connected c, a unix socket connection.
func PID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("peercred: not a unix socket connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid int
	var perr error
	if err := raw.Control(func(fd uintptr) { pid, perr = peerPID(int(fd)) }); err != nil {
		return 0, err
	}
	return pid, perr
}
