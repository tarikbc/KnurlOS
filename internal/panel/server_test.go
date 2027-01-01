package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/helper"
	"github.com/tarikbc/KnurlOS/internal/look"
)

// machine is the server that the panel looks at.
type machine struct {
	facts look.Facts
	err   error
	lines map[string][]string // "app:films"
	asked int
}

func (m *machine) source() Source {
	return Source{
		Look: func(context.Context) (look.Facts, error) {
			m.asked++
			text, _ := json.Marshal(m.facts) // each answer is a new one, as from the socket
			var f look.Facts
			return f, errors.Join(json.Unmarshal(text, &f), m.err)
		},
		Log: func(_ context.Context, kind, id string) ([]string, error) {
			m.asked++
			lines, ok := m.lines[kind+":"+id]
			if !ok {
				return nil, errors.Join(helper.ErrUnknown, m.err)
			}
			return lines, m.err
		},
	}
}

func part[T any](now time.Time, values T) look.Part[T] {
	return look.Part[T]{At: now.Add(-2 * time.Second), Values: values}
}

// goodFacts is a server with two disks, and all is well.
func goodFacts(now time.Time) look.Facts {
	return look.Facts{
		Now: now, Host: "nas",
		Storages: part(now, []look.Storage{
			{ID: "root", Path: "/", Used: 1, Free: 9, Want: 1, Have: 1, Counted: true, System: true, Fixed: true, Disks: []string{"card"}},
			{ID: "data", Name: "data", Path: "/media/data", Used: 1, Free: 9, Spare: 1, Want: 2, Have: 2, Counted: true, Fixed: true, Disks: []string{"a", "b"}},
		}),
		Disks: part(now, []look.Disk{
			{ID: "b", Serial: "9PX4", Size: 12, Kind: "hdd"}, {ID: "a", Serial: "7KD2", Size: 12, Kind: "hdd"}, {ID: "card", Serial: "0x1", Kind: "card"},
			{ID: "stick", Serial: "0", Outside: true},
		}),
		Health: part(now, map[string]look.Health{}), Memory: part(now, look.Memory{Total: 100, Used: 40, Free: 60}),
		Apps: part(now, []look.App{}), Machines: part(now, []look.Machine{}), Jobs: part(now, []look.Job{}), Services: part(now, []string{}),
	}
}

func withServer(t *testing.T) (*server, *machine, string) {
	t.Helper()
	m := &machine{facts: goodFacts(time.Now())}
	s := newServerWith(t, m.source()).withOwner()
	return s, m, s.send("POST", "/api/signin", `{"name":"João","password":"correct horse"}`).session(t)
}

// view is what the page gets.
type view struct {
	Now      time.Time
	Findings []struct {
		Key, Light, About string
		Values            map[string]string
	}
	Facts look.Facts
}

func (s *server) view(session string) (v view) {
	s.t.Helper()
	a := s.send("GET", "/api/server", "", session)
	if a.Code != 200 {
		s.t.Fatalf("%d %s", a.Code, a.Body)
	}
	if err := json.Unmarshal(a.Body.Bytes(), &v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (v view) keys() string {
	var keys []string
	for _, f := range v.Findings {
		keys = append(keys, f.Key)
	}
	return strings.Join(keys, " ")
}

func (m *machine) pull(id string) {
	m.facts.Disks.Values = without(m.facts.Disks.Values, id)
	m.facts.Storages.Values[1].Disks, m.facts.Storages.Values[1].Have, m.facts.Storages.Values[1].Spare = []string{"a"}, 1, 0
}

func without(disks []look.Disk, id string) (left []look.Disk) {
	for _, d := range disks {
		if d.ID != id {
			left = append(left, d)
		}
	}
	return left
}

func TestServer(t *testing.T) {
	s, m, session := withServer(t)
	v := s.view(session)
	if v.Findings == nil || v.keys() != "" || v.Facts.Host != "nas" || !v.Now.Equal(m.facts.Now) || !v.Facts.Now.IsZero() {
		t.Errorf("%+v", v)
	}
	names := map[string]string{}
	for _, d := range v.Facts.Disks.Values {
		names[d.ID] = d.Name
	}
	if names["a"] != "Disk 1" || names["b"] != "Disk 2" || names["card"] != "System disk" || names["stick"] != "USB disk" {
		t.Errorf("names: %v", names)
	}
	if n := v.Facts.Storages.Values[0].Name; n != "System disk" {
		t.Errorf("the storage of the system: %q", n)
	}

	m.pull("b")
	v = s.view(session)
	if v.keys() != "disk.gone" || v.Findings[0].About != "disk:b" || v.Findings[0].Values["disk"] != "Disk 2" || v.Findings[0].Values["form"] != "safe" || v.Findings[0].Values["serial"] != "9PX4" {
		t.Errorf("%+v", v.Findings)
	}
}

func TestForget(t *testing.T) {
	s, m, session := withServer(t)
	s.view(session)
	forget := func(id string) answer { return s.send("POST", "/api/known/forget", `{"id":"`+id+`"}`, session) }
	forget("b").want(t, 409, `{"error":"still_here"}`)
	forget("data").want(t, 409, `{"error":"still_here"}`)
	forget("nobody").want(t, 404, `{"error":"not_found"}`)

	good := m.facts
	m.pull("b")
	m.facts.Storages.Values = good.Storages.Values[:1] // both are gone
	if v := s.view(session); v.keys() != "disk.gone storage.gone" {
		t.Fatalf("%q", v.keys())
	}
	m.facts.Disks.Problem = look.Timeout
	forget("b").want(t, 503, `{"error":"helper_down"}`) // nobody knows if it is here
	m.facts.Disks.Problem = ""
	forget("b").want(t, 204, "")
	if v := s.view(session); v.keys() != "storage.gone" { // the other disk is here, its files are not
		t.Errorf("%q", v.keys())
	}
	forget("data").want(t, 204, "")
	if v := s.view(session); v.keys() != "" {
		t.Errorf("%q", v.keys())
	}

	m.facts = goodFacts(time.Now()) // it comes back
	s.view(session)
	m.pull("b")
	if v := s.view(session); v.keys() != "disk.gone" {
		t.Errorf("it is known again: %q", v.keys())
	}
}

// A new disk took the place of the old one. The red light ends by itself.
func TestNewDisk(t *testing.T) {
	s, m, session := withServer(t)
	s.view(session)
	m.pull("b")
	s.view(session)
	m.facts.Disks.Values = append(m.facts.Disks.Values, look.Disk{ID: "c", Serial: "3MT8"})
	data := &m.facts.Storages.Values[1]
	data.Disks, data.Work, data.Done = []string{"a", "c"}, "copy", .4
	if v := s.view(session); v.keys() != "disk.gone raid.copying" {
		t.Errorf("while it copies: %q", v.keys())
	}
	data.Have, data.Spare, data.Work, data.Done = 2, 1, "", 0
	if v := s.view(session); v.keys() != "" {
		t.Errorf("after the copy: %q", v.keys())
	}
}

// The panel reads what a disk says while it is awake, and remembers it.
func TestDiskThatFailsAndSleeps(t *testing.T) {
	s, m, session := withServer(t)
	sleeps := map[string]look.Health{"a": {Asleep: true}, "b": {Asleep: true}}
	m.facts.Health.Values = sleeps
	if v := s.view(session); v.keys() != "asleep" || v.Findings[0].Values["what"] != "health:Disk 2,health:Disk 1" {
		t.Errorf("they never said something: %+v", v.Findings)
	}
	m.facts.Health.Values = map[string]look.Health{"a": {Failing: true}, "b": {Temp: 36}}
	if v := s.view(session); v.keys() != "disk.failing" {
		t.Errorf("%+v", v.Findings)
	}
	m.facts.Health.Values = sleeps
	v := s.view(session)
	if v.keys() != "disk.failing" || v.Findings[0].About != "disk:a" || v.Findings[0].Values["form"] != "before" {
		t.Errorf("it sleeps: %+v", v.Findings)
	}
	if h := v.Facts.Health.Values; !h["a"].Failing || !h["a"].Asleep || h["a"].Read.IsZero() || h["b"].Read.IsZero() {
		t.Errorf("%+v", h)
	}
}

// Linux lets nobody write to the disk of the system after a fault. This is when the
// owner opens the panel.
func TestPanelThatCannotSave(t *testing.T) {
	s, m, session := withServer(t)
	s.view(session)
	db, err := sql.Open("sqlite", s.file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, what := range []string{"INSERT ON known", "UPDATE ON known", "DELETE ON known", "INSERT ON place", "UPDATE ON session"} {
		if _, err := db.Exec("CREATE TRIGGER '" + what + "' BEFORE " + what + " BEGIN SELECT RAISE(ABORT, 'the disk is broken'); END"); err != nil {
			t.Fatal(err)
		}
	}
	m.pull("b")
	m.facts.Storages.Values[0].ReadOnly = true
	m.facts.Disks.Values = append(m.facts.Disks.Values, look.Disk{ID: "c", Serial: "3MT8"})
	v := s.view(session)
	if v.keys() != "disk.gone storage.readonly" {
		t.Errorf("%q", v.keys())
	}
	if d := v.Facts.Disks.Values; d[len(d)-1].Name != "Disk 3" {
		t.Errorf("%+v", d)
	}
	// The new disk takes the place of the old one: no red light for it.
	data := &m.facts.Storages.Values[1]
	data.Disks, data.Have, data.Spare = []string{"a", "c"}, 2, 1
	if v := s.view(session); v.keys() != "storage.readonly" {
		t.Errorf("replaced: %q", v.keys())
	}
}

func TestNamesOfOtherDisks(t *testing.T) {
	s, m, session := withServer(t)
	m.facts.Disks.Values = append(m.facts.Disks.Values, look.Disk{ID: "sd", Kind: "sd", Outside: true}, look.Disk{ID: "EXAMPLE HDD12", Kind: "hdd", Early: true})
	names := map[string]string{}
	for _, d := range s.view(session).Facts.Disks.Values {
		names[d.ID] = d.Name
	}
	if names["sd"] != "Memory card" || names["stick"] != "USB disk" || names["EXAMPLE HDD12"] != "New disk" {
		t.Errorf("%v", names)
	}
}

func TestLogOfAnApp(t *testing.T) {
	s, m, session := withServer(t)
	m.lines = map[string][]string{"app:films": {"one", "<b>two</b>"}, "job:backup.service": nil}
	s.send("GET", "/api/log?app=films", "", session).want(t, 200, `{"lines":["one","<b>two</b>"]}`)
	s.send("GET", "/api/log?job=backup.service", "", session).want(t, 200, `{"lines":[]}`)
	s.send("GET", "/api/log?app=other", "", session).want(t, 404, `{"error":"not_found"}`)
	asked := m.asked
	for _, q := range []string{"", "?app=", "?app=films&job=backup.service", "?file=/etc/shadow"} {
		s.send("GET", "/api/log"+q, "", session).want(t, 400, `{"error":"bad_request"}`)
	}
	if m.asked != asked {
		t.Error("the helper got a wrong question")
	}
}

func TestHelperIsDown(t *testing.T) {
	s, m, session := withServer(t)
	m.err = errors.New("no helper")
	m.lines = map[string][]string{"app:films": {"one"}}
	for _, path := range []string{"/api/server", "/api/log?app=films"} {
		s.send("GET", path, "", session).want(t, 503, `{"error":"helper_down"}`)
	}
	s.send("POST", "/api/known/forget", `{"id":"b"}`, session).want(t, 503, `{"error":"helper_down"}`)
	if known, _ := s.store.Known(t.Context()); len(known) != 0 {
		t.Errorf("%+v", known)
	}
}

func TestStrangerSeesNothing(t *testing.T) {
	s, m, _ := withServer(t)
	// Only the database can have a family member now: there is no screen for it.
	db, err := sql.Open("sqlite", s.file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO person (name, name_key, role, password, created) SELECT 'Ana', 'ana', 'family', password, 0 FROM person"); err != nil {
		t.Fatal(err)
	}
	family := s.send("POST", "/api/signin", `{"name":"Ana","password":"correct horse"}`).session(t)
	for _, call := range []struct{ method, path, body string }{
		{"GET", "/api/server", ""}, {"GET", "/api/log?app=films", ""}, {"POST", "/api/known/forget", `{"id":"b"}`},
	} {
		s.send(call.method, call.path, call.body).want(t, 401, `{"error":"signin_needed"}`)
		s.send(call.method, call.path, call.body, "Cookie: __Host-knurlos=wrong").want(t, 401, `{"error":"signin_needed"}`)
		s.send(call.method, call.path, call.body, family).want(t, 403, `{"error":"not_owner"}`)
	}
	if m.asked != 0 {
		t.Error("somebody without rights made the server work")
	}
}

// The clock of the server jumps, or the panel has another time than the helper.
// Only the time between a look and its answer counts.
func TestWrongClock(t *testing.T) {
	s, m, session := withServer(t)
	for _, jump := range []int{3, -6} {
		now := time.Now().AddDate(jump, 0, 0)
		m.facts = goodFacts(now)
		v := s.view(session)
		if v.keys() != "" || !v.Now.Equal(now) || v.Now.Sub(v.Facts.Apps.At) != 2*time.Second {
			t.Errorf("%d years: %q, %v old", jump, v.keys(), v.Now.Sub(v.Facts.Apps.At))
		}
	}
}

// The command for the administrator gives the same as the API.
func TestAskServer(t *testing.T) {
	m := &machine{facts: goodFacts(time.Now())}
	r := startWith(t, m.source())
	text, err := AskServer(t.Context(), r.run)
	var v view
	if err != nil || json.Unmarshal(text, &v) != nil || v.Facts.Host != "nas" || v.keys() != "" {
		t.Errorf("%v %s", err, text)
	}
	m.err = errors.New("no helper")
	if _, err := AskServer(t.Context(), r.run); !errors.Is(err, ErrNoHelper) {
		t.Errorf("without the helper: %v", err)
	}
	if _, err := AskServer(t.Context(), t.TempDir()); !errors.Is(err, ErrNoPanel) {
		t.Errorf("without the panel: %v", err)
	}
}

// Sockets is what the real panel uses.
func TestSockets(t *testing.T) {
	path := filepath.Join(start(t).run, "helper.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	h := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/log" && r.URL.RawQuery == "job=a.service" {
			w.Write([]byte(`["one"]`))
			return
		}
		w.Write([]byte(`{"host":"nas"}`))
	})}
	go h.Serve(l)
	defer h.Close()
	source := Sockets(path, filepath.Join(filepath.Dir(path), "none.sock"))
	if _, err := source.Address.Status(t.Context()); err == nil {
		t.Error("no gate, and no error")
	}
	if f, err := source.Look(t.Context()); err != nil || f.Host != "nas" {
		t.Errorf("%v %+v", err, f)
	}
	if lines, err := source.Log(t.Context(), "job", "a.service"); err != nil || len(lines) != 1 {
		t.Errorf("%v %v", err, lines)
	}
}
