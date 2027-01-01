package look

import (
	"testing"
	"time"
)

func TestBootReason(t *testing.T) {
	for _, c := range []struct{ line, reason string }{{"", "unknown"}, {"power failed?", "unknown"}, {"The system will reboot at midnight", "unknown"}, {"System is rebooting (Scheduled reboot).", "scheduled"}} {
		root := t.TempDir()
		put(t, root, "proc/sys/kernel/random/boot_id", "78356b95-9f94-44f8-8b41-217ab58ef582\n")
		put(t, root, "proc/stat", "cpu 13\nbtime 1700000000\n")
		put(t, root, "previous-shutdown", c.line)
		b := BootState(t.Context(), root)
		if b.Cause != c.reason || b.ID == "" || !b.Start.Equal(time.Unix(1700000000, 0)) {
			t.Fatal(b)
		}
	}
}
