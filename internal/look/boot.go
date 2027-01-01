package look

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Boot struct {
	ID    string    `json:"-"`
	Start time.Time `json:"start,omitzero"`
	Cause string    `json:"cause"`
}

var bootOnce sync.Once
var boot Boot

// BootState never infers a power cut from an absent journal.
func BootState(ctx context.Context, root string) Boot {
	if root != "/" {
		return bootState(ctx, source(root))
	}
	bootOnce.Do(func() { boot = bootState(ctx, "/") })
	return boot
}

func bootState(ctx context.Context, s source) Boot {
	b := Boot{ID: s.text("proc/sys/kernel/random/boot_id"), Cause: "unknown"}
	for line := range strings.Lines(s.text("proc/stat")) {
		if strings.HasPrefix(line, "btime ") {
			if n, err := strconv.ParseInt(strings.TrimSpace(line[6:]), 10, 64); err == nil && n > 0 {
				b.Start = time.Unix(n, 0)
			}
		}
	}
	var message string
	if s == "/" {
		data, _ := output(ctx, "journalctl", "-b", "-1", "-u", "systemd-logind.service", "-n", "1", "--no-pager", "-o", "cat", "--grep=^System is rebooting")
		message = strings.TrimSpace(string(data))
	} else {
		message = s.text("previous-shutdown")
	}
	if message == "System is rebooting (Scheduled reboot)." {
		b.Cause = "scheduled"
	}
	return b
}
