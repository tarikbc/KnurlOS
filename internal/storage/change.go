package storage

import (
	"slices"
	"strings"
)

type transition struct {
	Layout Layout
	IDs    []string
	Set    []Disk
	Index  int
}

// A display label, including a complete serial, is never a selection.
func changePlan(p Plan, registered []Disk, oldCopies int) (transition, error) {
	t := transition{Index: -1, Set: slices.Clone(registered)}
	if len(registered) == 0 || oldCopies < 1 || oldCopies > 3 {
		return t, errSelection
	}
	for i, d := range registered {
		if d.ID == p.Intent.Source {
			t.Index = i
		}
	}
	copies := p.Intent.Copies
	switch p.Intent.Action {
	case "add":
		if copies == 0 {
			copies = oldCopies
		}
		if copies < oldCopies || len(p.Disks) != 1 || p.Disks[0].State != "blank" {
			return t, errSelection
		}
		t.Set = append(t.Set, p.Disks[0])
	case "replace":
		if t.Index < 0 || len(p.Disks) != 1 || p.Disks[0].State != "blank" {
			return t, errSelection
		}
		next := p.Disks[0]
		source := registered[t.Index]
		if source.Size == 0 || next.Size < source.Size || next.Physical == source.Physical {
			return t, errSelection
		}
		copies = oldCopies
		t.Set[t.Index] = next
	case "convert", "rebuild":
		if p.Intent.Action == "rebuild" {
			if t.Index < 0 || !strings.HasPrefix(p.Intent.Source, "missing-") || registered[t.Index].State != "missing" {
				return t, errSelection
			}
			t.Set = slices.Delete(t.Set, t.Index, t.Index+1)
			copies = oldCopies
		}
		if len(p.Disks) != len(t.Set) {
			return t, errSelection
		}
		for _, d := range t.Set {
			if !slices.ContainsFunc(p.Disks, func(x Disk) bool { return x.ID == d.ID && x.State == "managed" }) {
				return t, errSelection
			}
		}
	default:
		return t, errSelection
	}
	for _, d := range t.Set {
		if d.State == "missing" || slices.Contains(t.IDs, d.ID) {
			return t, errSelection
		}
		t.IDs = append(t.IDs, d.ID)
	}
	var err error
	t.Layout, err = LayoutFor(t.Set, copies)
	return t, err
}
