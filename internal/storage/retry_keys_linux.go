package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

func init() { continueKeys = retryKeys }

func retryKeys(ctx context.Context, r Request) (Result, error) {
	if !r.Slide || len(r.Secret) == 0 || len(r.Next) < 12 || !jobID.MatchString(r.ID) {
		return Result{}, errBad
	}
	last, e := jobs.latest()
	if e != nil || last == nil || last.ID != r.ID || last.Actor != r.Actor || last.Action != "recovery" && last.Action != "passphrase" {
		return Result{}, errChanged
	}
	if last.Phase != "needs_review" {
		if last.Phase == "complete" || running(last.Phase) {
			return Result{Job: last}, nil
		}
		return Result{}, errChanged
	}
	inv, err := Scan(ctx, "/")
	if err != nil || inv.Revision != r.Intent.Revision {
		return Result{}, errChanged
	}
	t, err := jobs.trail(r.ID)
	if err != nil || len(t.Slots) == 0 || len(t.Slots) != len(t.Members) || t.Actor != r.Actor {
		return Result{}, errAttention
	}
	p := Plan{ID: r.ID, Actor: r.Actor, OwnerName: r.OwnerName, Expires: time.Now().Add(2 * time.Minute), Intent: Intent{Action: last.Action, Revision: inv.Revision}}
	for _, target := range t.Members {
		for _, d := range inv.Disks {
			if d.ID == target.ID && d.State == "managed" {
				p.Disks = append(p.Disks, d)
				p.Intent.IDs = append(p.Intent.IDs, d.ID)
			}
		}
	}
	if !t.same(p) {
		return Result{}, errBinding
	}
	c := r.clone()
	receipt, e := jobs.submit(ctx, p, func(ctx context.Context, p Plan) error {
		defer c.Clear()
		devices, err := verifiedDevices(ctx, p)
		if err != nil {
			return err
		}
		defer closeAll(devices)
		stored, e := currentKey()
		if e != nil {
			return e
		}
		defer clear(stored)
		if bytes.Equal(c.Secret, stored) || bytes.Equal(c.Next, c.Secret) {
			return errBad
		}
		old, alternate := c.Secret, stored
		if p.Intent.Action == "recovery" {
			if !validPaper(c.Next) {
				return errBad
			}
			old, alternate = stored, c.Secret
		} else if bytes.Equal(c.Next, stored) {
			return errBad
		}
		var table []slots
		for i, f := range devices {
			if err := verifyKey(ctx, f, alternate, -1); err != nil {
				return err
			}
			slot := t.Slots[i]
			if slot.Number != p.Disks[i].Number || slot.Old == slot.New || slot.Old < 0 || slot.New < 0 {
				return errBinding
			}
			occupied, err := occupiedSlots(ctx, f)
			if err != nil {
				return err
			}
			if !occupied[slot.New] && !occupied[slot.Old] {
				return errAttention
			}
			if occupied[slot.New] && verifyKey(ctx, f, c.Next, slot.New) != nil {
				return errKey
			}
			if occupied[slot.Old] && !bytes.Equal(old, c.Next) && verifyKey(ctx, f, old, slot.Old) != nil {
				return errKey
			}
			if !occupied[slot.New] && bytes.Equal(old, c.Next) {
				return errAttention
			}
			table = append(table, slots{slot.Old, slot.New})
		}
		return finishKeys(ctx, p, devices, table, old, c.Next, true)
	}, true)
	if e != nil {
		c.Clear()
		return Result{}, e
	}
	return Result{Job: &receipt}, nil
}
func occupiedSlots(ctx context.Context, f *os.File) (map[int]bool, error) {
	data, e := volumeTool(ctx, []*os.File{f}, nil, crypt, "luksDump", "--dump-json-metadata", volumeFD)
	var h struct{ Keyslots map[string]json.RawMessage }
	if e != nil || !boundedLUKS(data) || json.Unmarshal(data, &h) != nil {
		return nil, errUnsupported
	}
	out := map[int]bool{}
	for k := range h.Keyslots {
		n, e := strconv.Atoi(k)
		if e != nil || n < 0 || n > 31 {
			return nil, errUnsupported
		}
		out[n] = true
	}
	return out, nil
}
func clearPaperChecks() error {
	for _, path := range []string{carePath, deferredPath} {
		raw, e := os.ReadFile(path)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		var c careRecord
		if e != nil || json.Unmarshal(raw, &c) != nil {
			return errJournal
		}
		c.resetPaper()
		data, e := json.Marshal(c)
		if e != nil || file.Save(path, data) != nil {
			return errJournal
		}
	}
	if e := os.Remove(stateDir + "/manual-check"); e != nil && !errors.Is(e, os.ErrNotExist) {
		return errJournal
	}
	return nil
}
