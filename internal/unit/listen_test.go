package unit

import (
	"os"
	"strconv"
	"testing"
)

func TestListenerNeedsSystemd(t *testing.T) {
	for _, c := range []struct{ pid, fds string }{{"", ""}, {"1", "1"}, {strconv.Itoa(os.Getpid()), "0"}, {strconv.Itoa(os.Getpid()), "2"}, {strconv.Itoa(os.Getpid()), "x"}} {
		t.Setenv("LISTEN_PID", c.pid)
		t.Setenv("LISTEN_FDS", c.fds)
		if l, err := Listener(); err == nil {
			t.Errorf("%+v: %v", c, l)
		}
	}
}
