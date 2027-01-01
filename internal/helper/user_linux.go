package helper

import (
	"errors"
	"net"
	"syscall"
)

// userOf gives the user on the other side. The kernel says it, not the program.
func userOf(c net.Conn) (uint32, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("this is not a local socket")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return 0, err
	}
	var who *syscall.Ucred
	var err2 error
	if err := raw.Control(func(fd uintptr) {
		who, err2 = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if err2 != nil {
		return 0, err2
	}
	return who.Uid, nil
}
