package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

// A private record of device bindings and the last completed boundaries.
// Keep the journal and the web receipt independent. No keys, paths, tokens,
// folder names, passwords or tool output belong in either record.
type planTrail struct {
	ID      string
	Actor   int64
	Action  string
	Copies  int
	Source  string
	Members []target
	Steps   []milestone
	Slots   []slotPair
}
type target struct {
	ID, Container, Device string
	Number                int
	Size                  uint64
}
type milestone struct {
	Step   string
	Member int
	At     time.Time
}
type slotPair struct{ Number, Old, New int }

func targets(p Plan) []target {
	var members []target
	for _, d := range p.Disks {
		members = append(members, target{d.ID, d.UUID, identity(d.WWN, d.Serial, d.PartUUID, d.Start), d.Number, d.Size})
	}
	return members
}
func (t planTrail) same(p Plan) bool {
	return p.Actor == t.Actor && p.ID == t.ID && p.Intent.Action == t.Action && p.Intent.Copies == t.Copies && p.Intent.Source == t.Source && slices.Equal(targets(p), t.Members)
}
func (j *journal) saveTrail(t planTrail) error {
	if !jobID.MatchString(t.ID) || t.Actor < 1 || len(t.Members) > 64 || len(t.Steps) > 1024 {
		return errJournal
	}
	data, e := json.Marshal(t)
	if e != nil || file.Save(filepath.Join(j.dir, "operation.json"), data) != nil {
		return errJournal
	}
	return nil
}
func (j *journal) startTrail(p Plan) error {
	return j.saveTrail(planTrail{ID: p.ID, Actor: p.Actor, Action: p.Intent.Action, Copies: p.Intent.Copies, Source: p.Intent.Source, Members: targets(p)})
}
func (j *journal) trail(id string) (planTrail, error) {
	b, e := os.ReadFile(filepath.Join(j.dir, "operation.json"))
	var t planTrail
	if e != nil || len(b) > 1<<20 || json.Unmarshal(b, &t) != nil || t.ID != id || !jobID.MatchString(id) {
		return planTrail{}, errJournal
	}
	return t, nil
}
func (j *journal) mark(id, step string, number int) error {
	t, e := j.trail(id)
	if e != nil {
		return e
	}
	t.Steps = append(t.Steps, milestone{step, number, time.Now().UTC()})
	return j.saveTrail(t)
}
func (c *careRecord) resetPaper() {
	c.KeyAt = time.Time{}
	c.Recovery = ""
	c.Last = slices.DeleteFunc(c.Last, func(r Receipt) bool { return r.Action == "keycheck" })
}
