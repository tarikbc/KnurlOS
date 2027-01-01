package helper

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
)

// AskEvents reads only the source that changed. A job must not start a
// SMART request, Docker connection or VM query. Keep the normal reader limits.
func AskEvents(ctx context.Context, socket, kind string) (f look.Facts, err error) {
	err = ask(ctx, socket, "/events?source="+url.QueryEscape(kind), &f)
	return
}

func (c *cell[T]) invalidate() {
	c.mu.Lock()
	c.read = time.Time{}
	c.mu.Unlock()
}

func (h *helper) events(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), waitTime)
	defer cancel()
	var f look.Facts
	switch kind := r.URL.Query().Get("source"); kind {
	case "jobs":
		h.jobs.invalidate()
		j := h.readJobs(ctx)
		f.Jobs, f.Services = j.jobs, j.services
	case "disks", "health":
		h.disks.invalidate()
		d := h.readDisks(ctx)
		f.Disks, f.Storages = d.disks, d.storages
		if kind == "health" {
			h.health.invalidate()
			f.Health = h.readHealth(ctx)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.Now = time.Now()
	send(w, f)
}
