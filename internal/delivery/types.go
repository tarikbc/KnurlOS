// Package delivery defines the messages between the panel and the gate.
// Credentials go to the gate only. Replies have separate, public types.
package delivery

import (
	"context"
	"errors"
	"time"
)

type Change struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Severity    string    `json:"severity"`
	Transition  string    `json:"transition"`
	Destination string    `json:"destination"`
	At          time.Time `json:"at"`
}

type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		Auth   string `json:"auth"`
		P256dh string `json:"p256dh"`
	} `json:"keys"`
}

type Request struct {
	ID           string       `json:"id,omitempty"`
	Subscription Subscription `json:"subscription,omitzero"`
	To           string       `json:"to,omitempty"`
	Host         string       `json:"host,omitempty"`
	Username     string       `json:"username,omitempty"`
	AppPassword  string       `json:"appPassword,omitempty"`
}

type Receipt struct {
	Attempt  time.Time `json:"attempt,omitzero"`
	Accepted time.Time `json:"accepted,omitzero"`
	Problem  string    `json:"problem,omitempty"`
}

type Channel struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Destination string `json:"destination"`
	Receipt
	Confirmed time.Time `json:"confirmed,omitzero"`
}
type Status struct {
	PublicKey string    `json:"publicKey"`
	Channels  []Channel `json:"channels"`
}

type SignalRequest struct {
	Action string `json:"action"`
	URL    string `json:"url,omitempty"`
}
type SignalStatus struct {
	Enabled bool `json:"enabled"`
	Receipt
}

var (
	ErrInvalid     = errors.New("invalid destination")
	ErrUnknown     = errors.New("unknown destination")
	ErrUnavailable = errors.New("delivery unavailable")
)

// Service is the private interface on the existing gate control socket.
type Service interface {
	Alerts(context.Context) (Status, error)
	AlertsEnabled(context.Context) (bool, error)
	ChangeAlert(context.Context, string, Request) (Channel, error)
	Deliver(context.Context, Change) error
	SignalStatus(context.Context) (SignalStatus, error)
	ChangeSignal(context.Context, SignalRequest) (SignalStatus, error)
}

// Replay contains no channel IDs, settings, addresses or raw findings. Pending
// includes work in flight. Refresh asks the observer to check active incidents
// for a changed set of receivers.
type Replay struct {
	Pending []Change `json:"pending"`
	Refresh bool     `json:"refresh"`
}
