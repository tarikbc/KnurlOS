// Package unit talks to systemd.
package unit

import (
	"net"
	"os"
)

// Ready tells systemd that the service has started. Without systemd it does
// nothing.
func Ready() error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	c, err := net.Dial("unixgram", path)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Write([]byte("READY=1"))
	return err
}
