package unit

import (
	"errors"
	"net"
	"os"
	"strconv"
)

// Listener gives the socket that systemd opened for this service.
func Listener() (net.Listener, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("this needs one socket from systemd")
	}
	f := os.NewFile(3, "socket") // man sd_listen_fds: the first one is always 3
	defer f.Close()
	return net.FileListener(f)
}

// Listen makes a socket. A file that is left from a crash goes away first.
func Listen(path string, rights os.FileMode) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, rights); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
