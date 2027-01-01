// Package passkey checks WebAuthn responses for the panel. Registration uses
// getPublicKey() with attestation "none". No device identity is requested.
package passkey

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
)

type Want struct {
	Challenge      []byte
	Origin, Domain string
}

type Registration struct{ ID, Client, Auth, Public []byte }
type Assertion struct{ ID, Client, Auth, Signature []byte }
type Key struct {
	ID, Public []byte
	Count      uint32
}

var invalid = errors.New("invalid passkey response")

// check checks the exact browser origin, including the port, independently
// from the RP ID. Only the main address and its home name share credentials.
func (w Want) check(client, auth []byte, create bool) bool {
	u, err := url.Parse(w.Origin)
	if err != nil || u.Scheme != "https" || w.Domain == "" || w.Origin != "https://"+u.Host ||
		(u.Hostname() != w.Domain && u.Hostname() != "home."+w.Domain) {
		return false
	}
	var c struct {
		Challenge, Origin, Type string
		CrossOrigin             bool
		TopOrigin               string
	}
	kind := "webauthn.get"
	if create {
		kind = "webauthn.create"
	}
	if len(w.Challenge) != 32 || json.Unmarshal(client, &c) != nil || c.Origin != w.Origin ||
		c.CrossOrigin || c.TopOrigin != "" || c.Type != kind || c.Challenge != base64.RawURLEncoding.EncodeToString(w.Challenge) {
		return false
	}
	hash := sha256.Sum256([]byte(w.Domain))
	if len(auth) < 37 || !bytes.Equal(auth[:32], hash[:]) {
		return false
	}
	const (
		present  = 1
		verified = 4
		eligible = 8
		backedUp = 16
		attested = 64
	)
	flags := auth[32]
	return flags&(present|verified) == present|verified && (flags&attested != 0) == create &&
		(flags&backedUp == 0 || flags&eligible != 0)
}

func parse(der []byte) crypto.PublicKey {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil
	}
	switch k := key.(type) {
	case ed25519.PublicKey:
		return k
	case *ecdsa.PublicKey:
		if k.Curve == elliptic.P256() {
			return k
		}
	case *rsa.PublicKey:
		if k.N.BitLen() >= 2048 && k.E >= 3 && k.E%2 == 1 {
			return k
		}
	}
	return nil
}

func Register(r Registration, w Want) (Key, error) {
	// After the fixed 37 bytes come the AAGUID, the ID length, the ID
	// and the credential key. The browser also supplies the key as DER.
	if !w.check(r.Client, r.Auth, true) || len(r.ID) == 0 || len(r.ID) > 1023 || len(r.Auth) <= 55+len(r.ID) ||
		int(binary.BigEndian.Uint16(r.Auth[53:])) != len(r.ID) || !bytes.Equal(r.ID, r.Auth[55:55+len(r.ID)]) || parse(r.Public) == nil {
		return Key{}, invalid
	}
	return Key{r.ID, r.Public, binary.BigEndian.Uint32(r.Auth[33:])}, nil
}

func Check(a Assertion, k Key, w Want) (uint32, error) {
	if len(k.ID) == 0 || !bytes.Equal(a.ID, k.ID) || !w.check(a.Client, a.Auth, false) {
		return 0, invalid
	}
	n := binary.BigEndian.Uint32(a.Auth[33:])
	if (n != 0 || k.Count != 0) && n <= k.Count {
		return 0, invalid
	}
	hash := sha256.Sum256(a.Client)
	message := append(bytes.Clone(a.Auth), hash[:]...)
	digest := sha256.Sum256(message)
	var ok bool
	switch key := parse(k.Public).(type) {
	case *ecdsa.PublicKey:
		ok = ecdsa.VerifyASN1(key, digest[:], a.Signature)
	case ed25519.PublicKey:
		ok = ed25519.Verify(key, message, a.Signature)
	case *rsa.PublicKey:
		ok = rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], a.Signature) == nil
	}
	if !ok {
		return 0, invalid
	}
	return n, nil
}
