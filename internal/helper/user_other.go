//go:build !linux

package helper

import (
	"net"
	"os"
)

// userOf is only for the tests on another system. KnurlOS runs on Linux.
func userOf(net.Conn) (uint32, error) { return uint32(os.Getuid()), nil }
