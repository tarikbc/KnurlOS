package panel

import (
	"net/http"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

func (a *api) signalRoutes(calls *http.ServeMux) {
	calls.HandleFunc("GET /api/signal", a.owner(a.signalStatus))
	calls.HandleFunc("POST /api/signal", a.owner(a.changeSignal))
}
func (a *api) signalStatus(w http.ResponseWriter, r *http.Request) {
	service := a.deliveryService(w, r)
	if service == nil {
		return
	}
	out, err := service.SignalStatus(r.Context())
	if err != nil {
		deliveryError(w, r, err)
		return
	}
	send(w, http.StatusOK, out)
}
func (a *api) changeSignal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		delivery.SignalRequest
		Password string
	}
	if !read(w, r, &in) || !a.samePerson(w, r, in.Password) {
		return
	}
	service := a.deliveryService(w, r)
	if service == nil {
		return
	}
	out, err := service.ChangeSignal(r.Context(), in.SignalRequest)
	if err != nil {
		deliveryError(w, r, err)
		return
	}
	send(w, http.StatusOK, out)
}
