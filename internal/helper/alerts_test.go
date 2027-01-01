package helper

import (
	"context"
	"github.com/tarikbc/KnurlOS/internal/look"
	"sync/atomic"
	"testing"
	"time"
)

func TestAlertReadOnlyTriggeredSource(t *testing.T) {
	var disks, jobs, health atomic.Int32
	r := readers{
		disks: func(context.Context) (look.Part[[]look.Storage], look.Part[[]look.Disk]) {
			disks.Add(1)
			return part([]look.Storage{}), part([]look.Disk{{ID: "disk"}})
		},
		jobs: func(context.Context) (look.Part[[]look.Job], look.Part[[]string]) {
			jobs.Add(1)
			return part([]look.Job{{ID: "copy"}}), part([]string{})
		},
		health: func(context.Context, []look.Disk) look.Part[map[string]look.Health] {
			health.Add(1)
			return part(map[string]look.Health{"disk": {Bad: 2}})
		},
	}
	socket, _ := start(t, r, me(), time.Minute)
	if f, err := AskEvents(t.Context(), socket, "jobs"); err != nil || len(f.Jobs.Values) != 1 || disks.Load() != 0 || health.Load() != 0 {
		t.Fatal(f, err)
	}
	if f, err := AskEvents(t.Context(), socket, "disks"); err != nil || len(f.Disks.Values) != 1 || jobs.Load() != 1 || health.Load() != 0 {
		t.Fatal(f, err)
	}
	if f, err := AskEvents(t.Context(), socket, "health"); err != nil || f.Health.Values["disk"].Bad != 2 {
		t.Fatal(f, err)
	}
	if _, err := AskEvents(t.Context(), socket, "unknown"); err == nil {
		t.Fatal("unknown event")
	}
}
