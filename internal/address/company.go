package address

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/libdns/cloudflare"
	"github.com/libdns/libdns"
)

const (
	recordLife  = 5 * time.Minute
	proofLife   = time.Minute // the shortest that the company takes
	companyTime = 20 * time.Second
)

// problem is an error that the owner gets to know by its name.
type problem struct {
	name, to, detail string
	owner            bool          // only the owner can change it
	wait             time.Duration // how long the company wants us to wait
	err              error
}

func (p *problem) Error() string {
	if p.err != nil {
		return p.name + ": " + p.err.Error()
	}
	return p.name
}

func (p *problem) Unwrap() error { return p.err }

func problemOf(err error) *problem {
	if p, ok := errors.AsType[*problem](err); ok {
		return p
	}
	return &problem{name: "dns_down", err: err}
}

// noAnswer tells no internet and a company that is down apart.
func noAnswer(err error, down string) *problem {
	_, name := errors.AsType[*net.DNSError](err)
	dial, ok := errors.AsType[*net.OpError](err)
	if name || ok && dial.Op == "dial" {
		down = "no_internet"
	}
	return &problem{name: down, err: err}
}

// company is where the domain of the owner is. Another one needs its own library
// and its own way to say why something does not work.
type company struct {
	*cloudflare.Provider
	calls *caller
}

func newCompany(way http.RoundTripper, token string) *company {
	calls := &caller{way: way}
	return &company{&cloudflare.Provider{APIToken: token, HTTPClient: calls}, calls}
}

func (j *job) company() *company { return newCompany(j.cfg.Company, j.Token) }

// caller is between the library and the network. The library gives only text for
// an error, and it reads a whole domain where we need one name.
type caller struct {
	way      http.RoundTripper
	name     string // only records with this name
	records  []recordInfo
	created  string
	expected string // provider ID for an update or deletion
}

func (c *caller) Do(r *http.Request) (*http.Response, error) {
	// The library resolves names a second time before PATCH and DELETE.
	// Never let that lookup redirect a write to another record.
	if c.expected != "" && (r.Method == http.MethodDelete || r.Method == http.MethodPatch) && !strings.HasSuffix(r.URL.Path, "/"+c.expected) {
		return nil, errors.New("the DNS record changed")
	}
	q := r.URL.Query()
	switch {
	case r.Method != http.MethodGet:
	case strings.HasSuffix(r.URL.Path, "/zones") && q.Get("name") == "":
		q.Set("per_page", "50") // the most
	case strings.HasSuffix(r.URL.Path, "/dns_records") && q.Get("name") == "" && c.name != "":
		q.Set("name", c.name)
	}
	r.URL.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(r.Context(), companyTime)
	defer cancel()
	a, err := c.way.RoundTrip(r.WithContext(ctx))
	if err != nil {
		return nil, noAnswer(err, "dns_down")
	}
	defer a.Body.Close()
	body, err := io.ReadAll(io.LimitReader(a.Body, 8<<20))
	if err != nil {
		return nil, noAnswer(err, "dns_down")
	}
	a.Body = io.NopCloser(bytes.NewReader(body))
	if a.StatusCode < 400 {
		// libdns drops Cloudflare IDs and proxy settings from the public record.
		// Keep the provider identity alongside the typed records, in page order.
		if strings.HasSuffix(r.URL.Path, "/dns_records") {
			if r.Method == http.MethodGet && c.name != "" {
				var page struct{ Result []recordInfo }
				if err := json.Unmarshal(body, &page); err != nil {
					return nil, err
				}
				c.records = append(c.records, page.Result...)
			} else if r.Method == http.MethodPost {
				var reply struct{ Result recordInfo }
				if err := json.Unmarshal(body, &reply); err != nil {
					return nil, err
				}
				c.created = reply.Result.ID
			}
		}
		return a, nil
	}
	var said struct {
		Errors []struct {
			Code    int
			Message string
		}
	}
	json.Unmarshal(body, &said) // without it, the status says enough
	code := 0
	if len(said.Errors) > 0 {
		code = said.Errors[0].Code
	}
	err = fmt.Errorf("status %d, %+v", a.StatusCode, said.Errors)
	switch {
	// The token is not known, or it does not look like one.
	case a.StatusCode == http.StatusUnauthorized, slices.Contains([]int{1000, 1001, 6003, 6111, 9109}, code):
		return nil, &problem{name: "token_wrong", owner: true, err: err}
	case a.StatusCode == http.StatusForbidden:
		return nil, &problem{name: "token_weak", owner: true, err: err}
	}
	if a.StatusCode == http.StatusTooManyRequests {
		return nil, &problem{name: "limit", err: err}
	} else if a.StatusCode < 500 {
		detail := ""
		if len(said.Errors) > 0 {
			detail = short(said.Errors[0].Message)
		}
		return nil, &problem{name: "dns_refused", detail: detail, owner: true, err: err}
	}
	return nil, &problem{name: "dns_down", err: err}
}

// zoneOf finds the domain at the company that has this name: the longest one.
func (c *company) zoneOf(ctx context.Context, name string) (zone string, err error) {
	all, err := c.ListZones(ctx)
	if err != nil {
		return "", err
	}
	for _, z := range all {
		z := strings.ToLower(strings.TrimSuffix(z.Name, "."))
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(zone) {
			zone = z
		}
	}
	if zone == "" {
		return "", &problem{name: "zone_missing", owner: true}
	}
	return zone, nil
}

type recordInfo struct {
	ID, Name, Type, Content string
	Proxied                 bool
	TTL                     int
	Modified                string `json:"modified_on"`
}

// found is a record that says where a name leads.
type found struct {
	libdns.Record
	to   string
	info recordInfo
}

// at gives the records that say where a name leads. Notes and mail do not count.
func (c *company) at(ctx context.Context, zone, name string) (all []found, err error) {
	c.calls.name, c.calls.records = name, nil
	defer func() { c.calls.name = "" }()
	records, err := c.GetRecords(ctx, zone)
	if err != nil {
		return nil, err
	}
	if len(records) != len(c.calls.records) {
		return nil, errors.New("missing DNS record information")
	}
	for i, r := range records {
		rr := r.RR()
		if slices.Contains([]string{"A", "AAAA", "CNAME", "HTTPS"}, rr.Type) && rr.Name == libdns.RelativeName(name, zone) {
			info := c.calls.records[i]
			if info.ID == "" || !strings.EqualFold(strings.TrimSuffix(info.Name, "."), name) || info.Type != rr.Type {
				return nil, errors.New("inconsistent DNS record information")
			}
			all = append(all, found{r, strings.TrimSuffix(rr.Data, "."), info})
		}
	}
	return all, nil
}

// write makes a name lead to one address. there is what the company has now, and
// ours is what we wrote before.
func (c *company) write(ctx context.Context, zone, name, to, ours string, there []found) (string, error) {
	record, err := libdns.RR{Name: libdns.RelativeName(name, zone), TTL: recordLife, Type: "A", Data: to}.Parse()
	if err != nil {
		return "", err
	}
	if len(there) == 1 && there[0].info.Type == "A" && !there[0].info.Proxied {
		old := there[0]
		if old.to == to {
			return old.info.ID, nil
		}
		if old.to == ours {
			c.calls.expected = old.info.ID
			defer func() { c.calls.expected = "" }()
			_, err := c.SetRecords(ctx, zone, []libdns.Record{record})
			return old.info.ID, err
		}
	}
	for _, r := range there {
		if err := c.remove(ctx, zone, r); err != nil {
			return "", err
		}
	}
	c.calls.created = ""
	if _, err = c.AppendRecords(ctx, zone, []libdns.Record{record}); err != nil {
		return "", err
	}
	if c.calls.created == "" {
		return "", errors.New("the company returned no record ID")
	}
	return c.calls.created, nil
}

func (c *company) remove(ctx context.Context, zone string, r found) error {
	c.calls.expected = r.info.ID
	defer func() { c.calls.expected = "" }()
	_, err := c.DeleteRecords(ctx, zone, []libdns.Record{r.Record})
	return err
}

/* ---------- Is it there? ---------- */

// nameServers gives the servers that know a domain first. Our own router can keep
// "there is no such name" for half an hour.
func nameServers(ctx context.Context, zone string) ([]string, error) {
	names, err := net.DefaultResolver.LookupNS(ctx, zone)
	if err != nil {
		return nil, err
	}
	var all []string
	for _, n := range names {
		if ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", n.Host); err == nil && len(ips) > 0 {
			all = append(all, net.JoinHostPort(ips[0].String(), "53"))
		}
	}
	return all, nil
}

func lookAddress(ctx context.Context, r *net.Resolver, name string) ([]string, error) {
	ips, err := r.LookupIP(ctx, "ip4", name+".")
	var all []string
	for _, ip := range ips {
		all = append(all, ip.String())
	}
	return all, err
}

func lookText(ctx context.Context, r *net.Resolver, name string) ([]string, error) {
	return r.LookupTXT(ctx, name+".")
}

// waitFor ends when each server of the domain has all values. A network can stop
// our way to these servers. Then the normal way has to be good enough.
func (j *job) waitFor(ctx context.Context, patience time.Duration, name string, want []string, look func(context.Context, *net.Resolver, string) ([]string, error)) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	var last error
	for {
		servers, err := j.cfg.Servers(ctx, j.Zone)
		var all []*net.Resolver
		for _, s := range servers {
			all = append(all, &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, s)
			}})
		}
		good, silent := err == nil && len(all) > 0, 0
		for _, r := range all {
			got, err := look(ctx, r, name)
			if e, ok := errors.AsType[*net.DNSError](err); ok && !e.IsNotFound {
				silent++
				last = err
				continue
			}
			good = good && !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(got, w) })
		}
		if len(all) > 0 && silent == len(all) {
			got, err := look(ctx, net.DefaultResolver, name)
			last = err
			good = !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(got, w) })
		}
		if good {
			return nil
		}
		select {
		case <-ctx.Done():
			return &problem{name: "name_not_seen", err: errors.Join(ctx.Err(), err, last)}
		case <-time.After(j.cfg.Ask):
		}
	}
}
