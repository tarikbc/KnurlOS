package people

import (
	"errors"
	"testing"

	"github.com/tarikbc/KnurlOS/internal/passkey"
)

func TestPasskeyReset(t *testing.T) {
	ctx := t.Context()
	s, _ := newStore(t)
	p := addOwner(t, s, "João", "correct horse")
	k := passkey.Key{ID: []byte("device"), Public: []byte("public")}
	const domain = "nas.example.net"
	if err := s.AddPasskey(ctx, p, domain, "Phone", k); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPasskey(ctx, p, domain, "Another", k); err == nil {
		t.Fatal("duplicate")
	}
	if _, _, err := s.Passkey(ctx, "other.example.net", k.ID); !errors.Is(err, ErrWrongSignIn) {
		t.Fatal("wrong domain", err)
	}
	got, who, err := s.Passkey(ctx, domain, k.ID)
	if err != nil || who != p || string(got.Public) != "public" {
		t.Fatal(who, err)
	}
	if err := s.UsedPasskey(ctx, p, k, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.UsedPasskey(ctx, p, k, 1); err == nil {
		t.Fatal("two changes from the same counter")
	}
	code, err := s.NewCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResetOwner(ctx, code, "a new password"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Passkey(ctx, domain, k.ID); !errors.Is(err, ErrWrongSignIn) {
		t.Fatal("old passkey", err)
	}
	if err := s.AddPasskey(ctx, p, domain, "Phone", k); err == nil {
		t.Fatal("old password proof survived reset")
	}
}
