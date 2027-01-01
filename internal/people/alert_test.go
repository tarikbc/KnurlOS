package people

import (
	"github.com/tarikbc/KnurlOS/internal/alert"
	"path/filepath"
	"testing"
	"time"
)

func TestAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	snapshot := alert.Snapshot{At: now, Lock: "closed"}
	first := alert.Changes(nil, snapshot, now)
	if len(first) != 1 {
		t.Fatal(first)
	}
	if err := store.RecordAlert(t.Context(), first[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prev, err := store.Incidents(t.Context())
	if err != nil || len(prev) != 1 {
		t.Fatal(prev, err)
	}
	if more := alert.Changes(prev, snapshot, now); len(more) != 0 {
		t.Fatal(more)
	}
	snapshot.Lock = "open"
	restored := alert.Changes(prev, snapshot, now)
	if len(restored) != 1 || restored[0].Transition != "resolved" || restored[0].ID != first[0].ID {
		t.Fatal(restored)
	}
	if err := store.RecordAlert(t.Context(), restored[0]); err != nil {
		t.Fatal(err)
	}
	if left, err := store.Incidents(t.Context()); err != nil || len(left) > 0 {
		t.Fatal(left, err)
	}
}
