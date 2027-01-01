package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

func fingerprint(p Plan) string { return identity(p.ID, p.Actor, p.Intent, p.Expires.UnixNano()) }
func saveReview(dir string, p Plan) error {
	if !jobID.MatchString(p.ID) || p.Actor < 1 {
		return errBad
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return errJournal
	}
	count := 0
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), "review-") {
			continue
		}
		if info, e := f.Info(); e == nil && time.Since(info.ModTime()) > 15*time.Minute {
			_ = os.Remove(filepath.Join(dir, f.Name()))
			continue
		}
		count++
	}
	if count >= 64 {
		return errWorking
	}
	if file.Save(filepath.Join(dir, "review-"+p.ID), []byte(fingerprint(p))) != nil {
		return errJournal
	}
	return nil
}
func reviewed(dir string, p Plan) bool {
	if !jobID.MatchString(p.ID) || p.Actor < 1 || !time.Now().Before(p.Expires) || time.Until(p.Expires) > 15*time.Minute {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "review-"+p.ID))
	return err == nil && string(b) == fingerprint(p)
}
func (r Request) clone() Request {
	r.Secret = bytes.Clone(r.Secret)
	r.Paper = bytes.Clone(r.Paper)
	r.Next = bytes.Clone(r.Next)
	return r
}

type handler func(context.Context, Plan, Request) error

var workers = map[string]handler{
	"keep": func(ctx context.Context, p Plan, r Request) error {
		_, err := KeepWithSecret(ctx, p, r.Secret)
		return err
	},
}

func summary(ctx context.Context, inv Inventory) *Summary {
	s := &Summary{Actions: []string{"preview", "keep"}}
	for _, d := range inv.Disks {
		if d.State == "managed" {
			s.Managed = true
			s.Members = append(s.Members, Member{d.ID, d.Number, d.Label, false})
		}
	}
	for _, fn := range observations {
		fn(ctx, inv, s)
	}
	return s
}

var observations []func(context.Context, Inventory, *Summary)
var continueKeys func(context.Context, Request) (Result, error)
var keyAccess func(context.Context, Request) (Result, error)

func Serve(ctx context.Context, r Request) Result {
	res, err := serve(ctx, r)
	if err != nil {
		return Result{Error: publicProblem(err)}
	}
	return res
}
func serve(ctx context.Context, r Request) (Result, error) {
	var res Result
	if r.Actor <= 0 {
		return res, errBad
	}
	switch r.Op {
	case "resume":
		if continueKeys == nil {
			return res, errUnsupported
		}
		return continueKeys(ctx, r)
	case "job":
		j, e := jobs.find(r.ID, r.Actor)
		if e != nil {
			return res, e
		}
		if j == nil {
			return res, errors.New("not_found")
		}
		return Result{Job: j}, nil
	case "reveal", "testpaper":
		if keyAccess == nil {
			return res, errUnsupported
		}
		f, e := jobs.acquire()
		if e != nil {
			return res, e
		}
		defer f.Close()
		return keyAccess(ctx, r)
	case "confirm":
		j, e := jobs.find(r.ID, r.Actor)
		if e != nil {
			return res, e
		}
		if j != nil {
			return Result{Job: j}, nil
		}
	case "preview", "plan", "scan", "recheck":
	default:
		return res, errBad
	}
	inv, err := Scan(ctx, "/")
	if err != nil {
		return res, err
	}
	if r.Op == "recheck" {
		review := Reconcile
		if r.Inspect {
			review = inspectUnwritten
		}
		job, e := jobs.recheck(ctx, r.ID, r.Actor, inv, review)
		return Result{Job: job}, e
	}
	if r.Op == "scan" {
		last, err := jobs.latest()
		if err != nil {
			return res, err
		}
		return Result{Inventory: inv, Summary: summary(ctx, inv), Job: last}, nil
	}
	p, err := Prepare(inv, r.Intent)
	if err != nil {
		return res, err
	}
	p.Actor = r.Actor
	p.OwnerName = r.OwnerName
	if !checkedExisting(runtimePath, p) {
		return res, errors.New("preview_required")
	}
	if r.Op == "preview" {
		if p.Intent.Action != "preview" {
			return res, errBad
		}
		f, e := jobs.acquire()
		if e != nil {
			return res, e
		}
		defer f.Close()
		output, err := Preview(ctx, p, r.Secret)
		if err != nil {
			return res, err
		}
		return Result{Preview: &output}, nil
	}
	fn := workers[p.Intent.Action]
	if fn == nil {
		return res, errUnsupported
	}
	if r.Op == "plan" {
		if err = saveReview(runtimePath, p); err != nil {
			return res, err
		}
		return Result{Plan: &p}, nil
	}
	p.ID, p.Expires = r.ID, r.Expires
	if !reviewed(runtimePath, p) {
		return res, errChanged
	}
	if !slices.Contains([]string{"keep", "restore", "check"}, r.Intent.Action) && !r.Slide {
		return res, errBad
	}
	if slices.Contains([]string{"create", "recovery", "migrate"}, r.Intent.Action) && !validPaper(r.Paper) {
		return res, errBad
	}
	// Ownership transfers to this closure only after the durable receipt.
	c := r.clone()
	item, err := jobs.begin(ctx, p, func(work context.Context, plan Plan) error {
		defer c.Clear()
		fresh, e := Scan(work, "/")
		if e != nil {
			return e
		}
		if fresh.Revision != plan.Intent.Revision {
			return errChanged
		}
		return fn(work, plan, c)
	})
	if err != nil {
		c.Clear()
		return res, err
	}
	_ = os.Remove(filepath.Join(runtimePath, "review-"+p.ID))
	return Result{Job: &item}, nil
}
