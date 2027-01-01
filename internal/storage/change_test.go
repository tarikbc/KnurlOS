package storage

import (
	"slices"
	"testing"
)

func TestChangeIdentity(t *testing.T) {
	a := Disk{Physical: "disk1", ID: "a", Number: 1, State: "managed", Label: "ABCD", Size: 2 << 30, Logical: 512, BlockSize: 4096}
	b := a
	b.Physical = "disk2"
	b.ID = "b"
	b.Number = 2
	c := a
	c.Physical = "disk3"
	c.ID = "c"
	c.Number = 3
	c.State = "blank"
	p := Plan{Intent: Intent{Action: "replace", Source: "a"}, Disks: []Disk{c}}
	result, err := changePlan(p, []Disk{a, b}, 2)
	if err != nil || !slices.Equal(result.IDs, []string{"c", "b"}) {
		t.Fatal(result, err)
	}
	p.Disks[0].Size = 1 << 30
	if _, err := changePlan(p, []Disk{a, b}, 2); err == nil {
		t.Fatal("too small")
	}
	p.Disks[0] = a
	if _, err := changePlan(p, []Disk{a, b}, 2); err == nil {
		t.Fatal("same physical disk")
	}
	p.Disks[0] = c
	p.Intent.Source = "ABCD"
	if _, err := changePlan(p, []Disk{a, b}, 2); err == nil {
		t.Fatal("suffix instead of ID")
	}
}
func TestLayoutTransition(t *testing.T) {
	a := Disk{Physical: "1", ID: "one", Number: 1, State: "managed", Size: 2 << 30, Logical: 512, BlockSize: 4096}
	b := a
	b.Physical = "2"
	b.ID = "two"
	b.Number = 2
	p := Plan{Intent: Intent{Action: "convert", Copies: 3}, Disks: []Disk{a, b}}
	if _, e := changePlan(p, []Disk{a, b}, 2); e == nil {
		t.Fatal("impossible protection")
	}
	p.Intent.Copies = 1
	if r, e := changePlan(p, []Disk{a, b}, 2); e != nil || r.Layout.Data != "single" {
		t.Fatal(r, e)
	}
	p.Disks = []Disk{a}
	if _, e := changePlan(p, []Disk{a, b}, 2); e == nil {
		t.Fatal("partial approval")
	}
	p.Intent.Action = "add"
	p.Disks = []Disk{b}
	p.Disks[0].State = "blank"
	p.Intent.Copies = 2
	if r, e := changePlan(p, []Disk{a}, 1); e != nil || r.Layout.Data != "raid1" {
		t.Fatal(r, e)
	}
}
