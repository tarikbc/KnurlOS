package gate

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	certEarly = 24 * time.Hour // a phone can be behind our clock
	certLife  = 800 * 24 * time.Hour
	certLast  = 30 * 24 * time.Hour // we make a new one this long before the end
)

// certificates gives the certificate of this server, and makes a new one when
// it is necessary.
type certificates struct {
	dir string
	now func() time.Time

	mu   sync.Mutex
	cert *tls.Certificate
}

// get is called for each new connection. So a clock that is corrected, or a
// certificate that ends, needs no new start.
func (c *certificates) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cert == nil {
		if saved, err := tls.LoadX509KeyPair(c.path("cert.pem"), c.path("key.pem")); err == nil {
			c.cert = &saved
		} else if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("the saved certificate is not good, I make a new one", "error", err)
		}
	}
	now := c.now()
	if c.cert != nil && !now.Before(c.cert.Leaf.NotBefore) && now.Before(c.cert.Leaf.NotAfter.Add(-certLast)) {
		return c.cert, nil
	}
	cert, err := c.make(now)
	if err != nil {
		return nil, err
	}
	c.cert = cert
	return cert, nil
}

func (c *certificates) path(name string) string { return filepath.Join(c.dir, name) }

func (c *certificates) make(now time.Time) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	from := now.Add(-certEarly).Truncate(time.Second)
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "KnurlOS"},
		NotBefore:             from,
		NotAfter:              from.Add(certLife),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              names(host),
		IPAddresses:           addresses(),
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certFile := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	keyFile := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})
	// If this fails, for example because the disk is full, the certificate still
	// works until the next start.
	if err := errors.Join(save(c.path("key.pem"), keyFile), save(c.path("cert.pem"), certFile)); err != nil {
		slog.Error("the new certificate is not saved", "error", err)
	}
	pair, err := tls.X509KeyPair(certFile, keyFile)
	return &pair, err
}

// save writes a new file and then gives it the name. After a power cut there is
// the old file or the new one, never a half one.
func save(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-") // only we can read it
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// names gives the names of this server in the home network.
func names(host string) []string {
	var all []string
	plain := !strings.ContainsFunc(host, func(r rune) bool { return r <= ' ' || r > '~' })
	if short, _, _ := strings.Cut(host, "."); short != "" && short != "localhost" && plain {
		all = append(all, host)
		if local := short + ".local"; local != host {
			all = append(all, local)
		}
	}
	return append(all, "localhost")
}

// addresses gives the addresses of this moment, and the ones of the server itself.
func addresses() []net.IP {
	all := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	found, _ := net.InterfaceAddrs()
	for _, a := range found {
		n, ok := a.(*net.IPNet)
		if ok && !n.IP.IsLinkLocalUnicast() && !slices.ContainsFunc(all, n.IP.Equal) {
			all = append(all, n.IP)
		}
	}
	return all
}
