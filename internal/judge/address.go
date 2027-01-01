package judge

import (
	"slices"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/address"
)

// endsSoon is when the owner gets to know that no new certificate comes. The gate
// tries for weeks before.
const endsSoon = 10 * 24 * time.Hour

// Address says what is wrong with the safe address. While the owner makes it, the
// page of the address says it.
func Address(s address.Status, now time.Time) []Finding {
	if s.Step != "done" {
		return nil
	}
	c := &court{}
	why := func(problem string) []string {
		if problem == "" {
			return []string{"form", "other"}
		}
		return []string{"why", problem, "domain", s.Domain, "to", s.To, "detail", s.Detail, "next", moment(s.Next)}
	}
	switch left := s.Until.Sub(now); {
	case s.Until.IsZero():
		c.add("address.missing", warn, "", nil)
	case left <= 0:
		c.add("address.ended", warn, "", nil, append(why(s.Problem), "date", moment(s.Until))...)
	case left < endsSoon && s.Problem != "":
		c.add("address.ends", warn, "", nil, append(why(s.Problem), "date", moment(s.Until))...)
	}
	switch {
	case s.Lost == "":
	case s.Lost != "network":
		c.add("address.unreachable", warn, "", nil, append(why(s.Lost), "form", "other")...)
	case s.Network == "":
		c.add("address.unreachable", warn, "", nil, "form", "unknown")
	default:
		c.add("address.unreachable", warn, "", nil, "network", s.Network)
	}
	return c.all
}

// Unseen says that the panel cannot see one part of the server.
func Unseen(what string) []Finding {
	c := &court{}
	c.add("unseen", warn, "", nil, "what", what)
	return c.all
}

// Join makes one list, in the same order as Judge.
func Join(lists ...[]Finding) []Finding {
	all, seen := []Finding{}, -1
	for _, f := range slices.Concat(lists...) {
		if f.Key != "unseen" {
			all = append(all, f)
		} else if seen < 0 {
			seen, all = len(all), append(all, f)
		} else {
			all[seen].Values = map[string]string{"what": strings.Join([]string{all[seen].Values["what"], f.Values["what"]}, ",")}
		}
	}
	// "Checking the server" and "no fault so far" are only for a list without a fault.
	if slices.ContainsFunc(all, func(f Finding) bool { return f.Light != "" }) {
		all = slices.DeleteFunc(all, func(f Finding) bool { return f.Light == "" })
	}
	sortFindings(all)
	return all
}
