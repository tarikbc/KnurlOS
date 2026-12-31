package gate

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// certOf gives what a visitor gets at this moment.
func certOf(t *testing.T, c *certificates) *x509.Certificate {
	t.Helper()
	got, err := c.get(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	x, err := x509.ParseCertificate(got.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func newCertificates(dir string, now time.Time) *certificates {
	return &certificates{dir: dir, now: func() time.Time { return now }}
}

var newYear = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func TestCertificateLife(t *testing.T) {
	dir := t.TempDir()
	x := certOf(t, newCertificates(dir, newYear))
	if life := x.NotAfter.Sub(x.NotBefore); life > 825*24*time.Hour || life < 799*24*time.Hour {
		t.Errorf("life %v", life)
	}
	if !x.NotBefore.Equal(newYear.Add(-24 * time.Hour)) {
		t.Errorf("starts %v", x.NotBefore)
	}
	if !slices.Contains(x.ExtKeyUsage, x509.ExtKeyUsageServerAuth) || x.IsCA {
		t.Errorf("use %v, CA %v", x.ExtKeyUsage, x.IsCA)
	}
	if k, ok := x.PublicKey.(*ecdsa.PublicKey); !ok || k.Curve.Params().Name != "P-256" {
		t.Errorf("key %T", x.PublicKey)
	}
	host, _ := os.Hostname()
	for _, name := range []string{host, "localhost", "127.0.0.1", "::1"} {
		if err := x.VerifyHostname(name); err != nil {
			t.Error(err)
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() && x.VerifyHostname(n.IP.String()) != nil {
			t.Errorf("%v is not in the certificate", n.IP)
		}
	}
	if i, err := os.Stat(filepath.Join(dir, "key.pem")); err != nil || i.Mode().Perm() != 0o600 {
		t.Errorf("the key: %v, %v", i.Mode(), err)
	}
}

func TestNamesOfTheServer(t *testing.T) {
	for host, want := range map[string][]string{
		"nas":              {"nas", "nas.local", "localhost"},
		"nas.home.example": {"nas.home.example", "nas.local", "localhost"},
		"nas.local":        {"nas.local", "localhost"},
		"localhost":        {"localhost"},
		"":                 {"localhost"},
		"józef":            {"localhost"},
	} {
		if got := names(host); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
}

func TestCertificateIsKept(t *testing.T) {
	dir := t.TempDir()
	first := certOf(t, newCertificates(dir, newYear))
	c := newCertificates(dir, newYear.Add(700*24*time.Hour))
	if !certOf(t, c).Equal(first) || !certOf(t, c).Equal(first) {
		t.Fatal("another certificate after a new start")
	}
}

func TestCertificateIsMadeAgainBeforeItEnds(t *testing.T) {
	c := newCertificates(t.TempDir(), newYear)
	first := certOf(t, c)
	c.now = func() time.Time { return first.NotAfter.Add(-31 * 24 * time.Hour) }
	if !certOf(t, c).Equal(first) {
		t.Fatal("too early")
	}
	c.now = func() time.Time { return first.NotAfter.Add(-29 * 24 * time.Hour) }
	if certOf(t, c).Equal(first) {
		t.Fatal("too late")
	}
}

func TestBrokenCertificate(t *testing.T) {
	for _, name := range []string{"cert.pem", "key.pem"} {
		dir := t.TempDir()
		first := certOf(t, newCertificates(dir, newYear))
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(path, b[:len(b)/2], 0o600)
		second := certOf(t, newCertificates(dir, newYear))
		if second.Equal(first) {
			t.Fatal("the same certificate from half a file")
		}
		if !certOf(t, newCertificates(dir, newYear)).Equal(second) {
			t.Fatal("the new one is not saved")
		}
	}
}

func TestClockWasWrong(t *testing.T) {
	for _, wrong := range []time.Time{time.Unix(100, 0), newYear.AddDate(20, 0, 0)} {
		c := newCertificates(t.TempDir(), wrong)
		first := certOf(t, c)
		c.now = func() time.Time { return newYear }
		second := certOf(t, c) // the next connection, without a new start
		if second.Equal(first) || newYear.Before(second.NotBefore) || newYear.After(second.NotAfter) {
			t.Fatalf("made in %v: %v to %v", wrong, second.NotBefore, second.NotAfter)
		}
	}
}

// With a full disk the owner must still reach the panel, to see that it is full.
func TestCertificateWithoutDisk(t *testing.T) {
	c := newCertificates(filepath.Join(t.TempDir(), "no such folder"), newYear)
	first := certOf(t, c)
	if !certOf(t, c).Equal(first) {
		t.Fatal("a new one for each visitor")
	}
}

func TestNoOldFilesStay(t *testing.T) {
	dir := t.TempDir()
	certOf(t, newCertificates(dir, newYear))
	files, _ := os.ReadDir(dir)
	var all bytes.Buffer
	for _, f := range files {
		all.WriteString(f.Name() + " ")
	}
	if all.String() != "cert.pem key.pem " {
		t.Fatal(all.String())
	}
}
