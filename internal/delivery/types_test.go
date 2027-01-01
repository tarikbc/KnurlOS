package delivery

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNoDeliverySecrets(t *testing.T) {
	b, err := json.Marshal(Status{PublicKey: "public", Channels: []Channel{{ID: "one", Kind: "push", Destination: "example.net"}}})
	if err != nil || strings.Contains(string(b), "subscription") || !strings.Contains(string(b), `"publicKey":"public"`) {
		t.Fatal(string(b), err)
	}
}
