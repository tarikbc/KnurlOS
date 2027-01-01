package passkey

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"testing"
)

func client(kind string, w Want) []byte {
	return fmt.Appendf(nil, `{"type":"webauthn.%s","challenge":"%s","origin":"%s","crossOrigin":false}`, kind, base64.RawURLEncoding.EncodeToString(w.Challenge), w.Origin)
}

func data(domain string, flags byte, count uint32) []byte {
	hash := sha256.Sum256([]byte(domain))
	return binary.BigEndian.AppendUint32(append(hash[:], flags), count)
}

func register(t *testing.T, pub crypto.PublicKey, w Want) Registration {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	id := []byte("test-key")
	auth := append(data(w.Domain, 0x45, 0), make([]byte, 16)...)
	auth = append(binary.BigEndian.AppendUint16(auth, uint16(len(id))), id...)
	return Registration{ID: id, Client: client("create", w), Auth: append(auth, 0xa0), Public: der}
}

func assertion(t *testing.T, key crypto.Signer, w Want, flags byte, count uint32) Assertion {
	t.Helper()
	a := Assertion{ID: []byte("test-key"), Client: client("get", w), Auth: data(w.Domain, flags, count)}
	digest := sha256.Sum256(a.Client)
	msg := append(bytes.Clone(a.Auth), digest[:]...)
	opt := crypto.Hash(0)
	if _, ed := key.(ed25519.PrivateKey); !ed {
		sum := sha256.Sum256(msg)
		msg = sum[:]
		opt = crypto.SHA256
	}
	sig, err := key.Sign(rand.Reader, msg, opt)
	if err != nil {
		t.Fatal(err)
	}
	a.Signature = sig
	return a
}

func TestDevice(t *testing.T) {
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	rs, _ := rsa.GenerateKey(rand.Reader, 2048)
	w := Want{bytes.Repeat([]byte{23}, 32), "https://home.nas.example.net:8443", "nas.example.net"}
	for _, priv := range []crypto.Signer{ec, ed, rs} {
		r := register(t, priv.Public(), w)
		k, err := Register(r, w)
		if err != nil {
			t.Fatal(err)
		}
		a := assertion(t, priv, w, 5, 0)
		if n, err := Check(a, k, w); err != nil || n != 0 {
			t.Fatal("zero counter", n, err)
		}
		if n, err := Check(assertion(t, priv, w, 5, 4), k, w); err != nil || n != 4 {
			t.Fatal("new counter", n, err)
		}
		for _, bad := range []Want{{make([]byte, 32), w.Origin, w.Domain}, {w.Challenge, "https://nas.example.net", w.Domain}, {w.Challenge, w.Origin, "other.example.net"}} {
			if _, err := Check(a, k, bad); err == nil {
				t.Error("wrong request accepted")
			}
			if _, err := Register(r, bad); err == nil {
				t.Error("wrong registration accepted")
			}
		}
		for _, f := range []byte{1, 4, 0x15, 0x45} {
			if _, err := Check(assertion(t, priv, w, f, 0), k, w); err == nil {
				t.Errorf("flags %x", f)
			}
		}
		a.Signature[0] ^= 1
		if _, err := Check(a, k, w); err == nil {
			t.Error("changed signature")
		}
		k.Count = 4
		for _, n := range []uint32{0, 3, 4} {
			if _, err := Check(assertion(t, priv, w, 5, n), k, w); err == nil {
				t.Error("old counter", n)
			}
		}
		r.Auth[32] = 0x41
		if _, err := Register(r, w); err == nil {
			t.Error("no verification")
		}
		r.Auth[32] = 0x45
		r.ID = []byte("another")
		if _, err := Register(r, w); err == nil {
			t.Error("unrelated credential ID")
		}
		for n := range 55 {
			r.Auth = r.Auth[:cap(r.Auth)]
			if _, err := Register(Registration{Auth: r.Auth[:n], Client: r.Client, ID: r.ID, Public: r.Public}, w); err == nil {
				t.Fatal("short data", n)
			}
		}
	}
	for _, pub := range []any{&rsa.PublicKey{N: ec.X, E: 65537}, &ecdsa.PublicKey{Curve: elliptic.P384(), X: elliptic.P384().Params().Gx, Y: elliptic.P384().Params().Gy}} {
		if _, err := Register(register(t, pub, w), w); err == nil {
			t.Error("unsupported key")
		}
	}
}

// W3C WebAuthn Level 3, section 16.3. The browser returns the public key as
// SubjectPublicKeyInfo. The registration has UV, the assertion does not.
func TestW3C(t *testing.T) {
	decode := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	w := Want{decode("7869c2b772d4b58eba9378cf8f29e26cf935aa77df0da89fa99c0bdc0a76f7e5"), "https://example.org", "example.org"}
	r := Registration{ID: decode("455ef34e2043a87db3d4afeb39bbcb6cc32df9347c789a865ecdca129cbef58c"), Auth: decode("bfabc37432958b063360d3ad6461c9c4735ae7f8edd46592a5e0f01452b2e4b55d00000000df850e09db6afbdfab51697791506cfc0020455ef34e2043a87db3d4afeb39bbcb6cc32df9347c789a865ecdca129cbef58ca5010203262001215820eb151c8176b225cc651559fecf07af450fd85802046656b34c18f6cf193843c5225820927b8aa427a2be1b8834d233a2d34f61f13bfd44119c325d5896e183fee484f2"),
		Client: decode("7b2274797065223a22776562617574686e2e637265617465222c226368616c6c656e6765223a2265476e4374334c55745936366b336a506a796e6962506b31716e666644616966715a774c33417032392d55222c226f726967696e223a2268747470733a2f2f6578616d706c652e6f7267222c2263726f73734f726967696e223a66616c73652c22657874726144617461223a22636c69656e74446174614a534f4e206d617920626520657874656e6465642077697468206164646974696f6e616c206669656c647320696e20746865206675747572652c207375636820617320746869733a205539685458764b453255526b4d6e625f307859485667227d"),
		Public: decode("3059301306072a8648ce3d020106082a8648ce3d03010703420004eb151c8176b225cc651559fecf07af450fd85802046656b34c18f6cf193843c5927b8aa427a2be1b8834d233a2d34f61f13bfd44119c325d5896e183fee484f2")}
	k, err := Register(r, w)
	if err != nil {
		t.Fatal(err)
	}
	w.Challenge = decode("4478a10b1352348dd160c1353b0d469b5db19eb91c27f7dfa6fed39fe26af20b")
	a := Assertion{ID: r.ID, Auth: decode("bfabc37432958b063360d3ad6461c9c4735ae7f8edd46592a5e0f01452b2e4b50900000000"), Client: decode("7b2274797065223a22776562617574686e2e676574222c226368616c6c656e6765223a225248696843784e534e493352594d45314f7731476d3132786e726b634a5f6666707637546e2d4a71386773222c226f726967696e223a2268747470733a2f2f6578616d706c652e6f7267222c2263726f73734f726967696e223a66616c73652c22657874726144617461223a22636c69656e74446174614a534f4e206d617920626520657874656e6465642077697468206164646974696f6e616c206669656c647320696e20746865206675747572652c207375636820617320746869733a206754623533727a36456853576f6d58477a696d433151227d"), Signature: decode("304402203310b9431903c401f1be2bdc8d23a4007682dbbddcf846994947b7f465daf84002204e94dd00047b316061b3b99772b7efd95994a83ef584b3b6b825ea3550251b66")}
	if _, err := Check(a, k, w); err == nil {
		t.Fatal("user verification is mandatory")
	}
}
