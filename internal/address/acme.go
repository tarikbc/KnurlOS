package address

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/libdns/libdns"
	"golang.org/x/crypto/acme"

	"github.com/tarikbc/KnurlOS/internal/file"
)

const (
	proofTime = 15 * time.Minute // for all steps of one certificate
	cleanTime = 30 * time.Second
	detailMax = 300
)

// issued is a certificate, and the company that gave it. The one of a test company
// is never good enough.
type issued struct {
	*tls.Certificate
	from string
}

const fromLine = "From: "

// savedCert gives the certificate of an earlier day, if it is for this name.
func (a *Address) savedCert(m memory) *issued {
	b, err := os.ReadFile(a.path(certFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var c tls.Certificate
	if err == nil {
		c, err = tls.X509KeyPair(b, b)
	}
	if err != nil {
		slog.Warn("the saved certificate of the safe address is not good, I get a new one", "error", err)
		return nil
	}
	if c.Leaf.VerifyHostname(m.Domain) != nil {
		return nil
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return &issued{&c, strings.TrimPrefix(line, fromLine)}
}

// account gives the key of our account at the certificate company.
func (a *Address) account() (crypto.Signer, error) {
	b, err := os.ReadFile(a.path(accountFile))
	if block, _ := pem.Decode(b); err == nil && block != nil {
		if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if key, ok := key.(crypto.Signer); ok {
				return key, nil
			}
		}
	}
	key, secret, err := newKey()
	if err != nil {
		return nil, err
	}
	return key, file.Save(a.path(accountFile), secret)
}

func newKey() (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	return key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}), err
}

// prove gets a new certificate for the name and all names below it. To show that
// the domain is ours, we write two records there and delete them at the end.
func (j *job) prove(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, proofTime)
	defer cancel()
	key, err := j.account()
	if err != nil {
		return &problem{name: "proof_failed", err: err}
	}
	c := &acme.Client{Key: key, DirectoryURL: j.cfg.Directory, UserAgent: "KnurlOS", RetryBackoff: j.retry,
		HTTPClient: &http.Client{Timeout: 30 * time.Second, Transport: j.cfg.Issuer}}
	if _, err := c.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return refused(err)
	}
	names := []string{j.Domain, "*." + j.Domain}
	order, err := c.AuthorizeOrder(ctx, acme.DomainIDs(names...))
	if err != nil {
		return refused(err)
	}
	var (
		values  []string
		proofs  []*acme.Challenge
		waiting []string
	)
	for _, u := range order.AuthzURLs {
		z, err := c.GetAuthorization(ctx, u)
		if err != nil {
			return refused(err)
		}
		if z.Status == acme.StatusValid {
			continue // from some hours ago
		}
		i := slices.IndexFunc(z.Challenges, func(p *acme.Challenge) bool { return p.Type == "dns-01" })
		if i < 0 {
			return &problem{name: "proof_failed", err: errors.New("no proof with a record is possible")}
		}
		value, err := c.DNS01ChallengeRecord(z.Challenges[i].Token)
		if err != nil {
			return &problem{name: "proof_failed", err: err}
		}
		values, proofs, waiting = append(values, value), append(proofs, z.Challenges[i]), append(waiting, u)
	}
	if len(values) > 0 {
		defer j.clean(ctx)
		if err := j.show(ctx, values); err != nil {
			return err
		}
	}
	for _, p := range proofs {
		if _, err := c.Accept(ctx, p); err != nil {
			return refused(err)
		}
	}
	for _, u := range waiting {
		if _, err := c.WaitAuthorization(ctx, u); err != nil {
			return refused(err)
		}
	}
	if order, err = c.WaitOrder(ctx, order.URI); err != nil {
		return refused(err)
	}
	return j.fetch(ctx, c, order, names)
}

// show writes the values and waits until the servers of the domain have them.
func (j *job) show(ctx context.Context, values []string) error {
	company := j.company()
	if len(j.Proof) > 0 { // from before a power cut
		if err := j.hide(ctx, company); err != nil {
			return err
		}
	}
	j.Proof = values
	if err := j.keep(); err != nil { // first, so that we always know what to delete
		return err
	}
	for _, v := range values {
		if _, err := company.AppendRecords(ctx, j.Zone, []libdns.Record{j.proofRecord(v)}); err != nil {
			return err
		}
	}
	return j.waitFor(ctx, j.cfg.Patience, "_acme-challenge."+j.Domain, values, lookText)
}

func (j *job) proofRecord(value string) libdns.Record {
	return libdns.TXT{Name: libdns.RelativeName("_acme-challenge."+j.Domain, j.Zone), TTL: proofLife, Text: value}
}

// clean deletes the proof records, also when the proof failed or the gate ends.
func (j *job) clean(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanTime)
	defer cancel()
	if err := j.hide(ctx, j.company()); err != nil {
		slog.Warn("the proof is still at the company, I delete it the next time", "error", err)
	}
}

func (j *job) hide(ctx context.Context, c *company) error {
	for len(j.Proof) > 0 {
		if _, err := c.DeleteRecords(ctx, j.Zone, []libdns.Record{j.proofRecord(j.Proof[0])}); err != nil {
			return err
		}
		j.Proof = j.Proof[1:]
	}
	if err := j.keep(); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// fetch gets the certificate and takes it into use.
func (j *job) fetch(ctx context.Context, c *acme.Client, order *acme.Order, names []string) error {
	key, secret, err := newKey()
	if err != nil {
		return err
	}
	request, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: names}, key)
	if err != nil {
		return err
	}
	chain, certificateURL, err := c.CreateCertFromOrder(ctx, order, request, true)
	// The order succeeded if we have a certificate URL. A replica can still
	// return 404 for that URL. Keep the key and retry only the download.
	for attempt := 0; certificateURL != "" && err != nil; attempt++ {
		response, ok := errors.AsType[*acme.Error](err)
		if !ok || response.StatusCode != http.StatusNotFound {
			break
		}
		if attempt == 3 {
			return &problem{name: "acme_down", err: err}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(j.cfg.Ask << attempt):
		}
		chain, err = c.FetchCert(ctx, certificateURL, true)
	}
	if err != nil {
		return refused(err)
	}
	all := bytes.NewBufferString(fromLine + j.cfg.Directory + "\n")
	all.Write(secret)
	for _, b := range chain {
		pem.Encode(all, &pem.Block{Type: "CERTIFICATE", Bytes: b})
	}
	cert, err := tls.X509KeyPair(all.Bytes(), all.Bytes())
	if err != nil {
		return &problem{name: "proof_failed", err: err}
	}
	j.mu.Lock()
	ours := j.number == j.Address.number
	if ours {
		j.cert = &issued{&cert, j.cfg.Directory}
	}
	j.mu.Unlock()
	if !ours {
		return context.Canceled
	}
	// If this fails, for example because the disk is full, the certificate still
	// works until the next start.
	if err := file.Save(j.path(certFile), all.Bytes()); err != nil {
		slog.Error("the new certificate is not saved", "error", err)
	}
	return nil
}

// retry is how long the library waits until it asks the same again.
func (j *job) retry(n int, _ *http.Request, a *http.Response) time.Duration {
	if n > 3 || a != nil && a.StatusCode == http.StatusTooManyRequests {
		return -1
	}
	return time.Duration(n) * j.cfg.Ask / 4
}

// refused says why there is no certificate.
func refused(err error) error {
	if wait, yes := acme.RateLimit(err); yes {
		return &problem{name: "limit", wait: wait, err: err}
	}
	if e, ok := errors.AsType[*acme.Error](err); ok && e.StatusCode < 500 {
		return &problem{name: "proof_failed", detail: short(e.Detail), err: err}
	} else if ok {
		return &problem{name: "acme_down", err: err}
	}
	if e, ok := errors.AsType[*acme.AuthorizationError](err); ok {
		detail := ""
		for _, e := range e.Errors {
			if e, ok := errors.AsType[*acme.Error](e); ok {
				detail = e.Detail
			}
		}
		return &problem{name: "proof_failed", detail: short(detail), err: err}
	}
	if e, ok := errors.AsType[*acme.OrderError](err); ok {
		p := &problem{name: "proof_failed", err: err}
		if e.Problem != nil {
			p.detail = short(e.Problem.Detail)
		}
		return p
	}
	return noAnswer(err, "acme_down")
}

// short makes one line from the words of another company.
func short(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if len(s) > detailMax {
		s = strings.ToValidUTF8(s[:detailMax], "") + "…"
	}
	return s
}
