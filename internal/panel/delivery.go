package panel

import (
	"errors"
	"net/http"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

// Delivery is optional for hosts that provide only a read-only panel.
func (a *api) deliveryService(w http.ResponseWriter, r *http.Request) delivery.Service {
	service, ok := a.watch.Address.(delivery.Service)
	if !ok {
		fail(w, r, errGateDown)
		return nil
	}
	return service
}

// Only named errors cross the boundary. An underlying transport error can
// contain a subscription URL, a private path, or a mail provider's reply.
func deliveryError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, delivery.ErrInvalid):
		send(w, http.StatusBadRequest, failure{Error: "invalid_destination"})
	case errors.Is(err, delivery.ErrUnknown):
		send(w, http.StatusNotFound, failure{Error: "not_found"})
	default:
		fail(w, r, errGateDown)
	}
}

func (a *api) deliveryRoutes(calls *http.ServeMux) {
	calls.HandleFunc("GET /api/alerts", a.owner(a.alertSettings))
	for _, action := range []string{"subscribe", "email", "test", "confirm", "remove"} {
		calls.HandleFunc("POST /api/alerts/"+action, a.owner(func(w http.ResponseWriter, r *http.Request) { a.changeAlert(w, r, action) }))
	}
}
func (a *api) alertSettings(w http.ResponseWriter, r *http.Request) {
	service := a.deliveryService(w, r)
	if service == nil {
		return
	}
	settings, err := service.Alerts(r.Context())
	if err != nil {
		deliveryError(w, r, err)
		return
	}
	send(w, http.StatusOK, settings)
}
func (a *api) changeAlert(w http.ResponseWriter, r *http.Request, action string) {
	var in struct {
		delivery.Request
		Password string
	}
	if !read(w, r, &in) {
		return
	}
	if action != "confirm" && !a.samePerson(w, r, in.Password) {
		return
	}
	if action == "subscribe" && a.origin(r).domain == "" {
		deliveryError(w, r, delivery.ErrInvalid)
		return
	}
	service := a.deliveryService(w, r)
	if service == nil {
		return
	}
	channel, err := service.ChangeAlert(r.Context(), action, in.Request)
	if err != nil {
		deliveryError(w, r, err)
		return
	}
	if a.watch.Alerts != nil {
		a.watch.Alerts.Refresh()
	}
	if action == "remove" {
		send(w, http.StatusNoContent, nil)
		return
	}
	send(w, http.StatusOK, channel)
}
