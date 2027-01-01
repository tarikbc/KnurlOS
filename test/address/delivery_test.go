package address

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/delivery"
)

type privateDelivery struct {
	delivery.Service
	got atomic.Value
}

func (d *privateDelivery) ChangeAlert(_ context.Context, action string, in delivery.Request) (delivery.Channel, error) {
	d.got.Store(in.AppPassword)
	if action == "email" {
		return delivery.Channel{ID: "first", Kind: "email", Destination: "a***@sample.org"}, nil
	}
	return delivery.Channel{}, errors.New(in.AppPassword)
}
func (d *privateDelivery) ChangeSignal(_ context.Context, in delivery.SignalRequest) (delivery.SignalStatus, error) {
	d.got.Store(in.URL)
	return delivery.SignalStatus{Enabled: true}, nil
}
func TestNoDeliverySecrets(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &privateDelivery{}
	s := &http.Server{Handler: address.Handler(address.New(address.Config{Dir: t.TempDir()}), d)}
	go s.Serve(l)
	defer s.Close()
	client := address.At(sock)
	const secret = "password-that-must-not-escape"
	ch, err := client.ChangeAlert(t.Context(), "email", delivery.Request{AppPassword: secret})
	wire, _ := json.Marshal(ch)
	if err != nil || d.got.Load() != secret || strings.Contains(string(wire), secret) {
		t.Fatal("credentials in response", err)
	}
	if _, err = client.ChangeAlert(t.Context(), "test", delivery.Request{AppPassword: secret}); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("credentials in error")
	}
	reply, err := client.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "set", URL: "https://example.org/" + secret})
	b, _ := json.Marshal(reply)
	if err != nil || !strings.HasSuffix(d.got.Load().(string), secret) || strings.Contains(string(b), secret) {
		t.Fatal("signal exposed", err)
	}
}
