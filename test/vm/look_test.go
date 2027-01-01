package vm

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// facts is the part of the answer of the helper that this test needs.
type facts struct {
	Storages struct {
		Problem string
		Values  []struct {
			ID, Path, Kind    string
			Used, Free        uint64
			Spare, Want, Have int
			ReadOnly, Fixed   bool
			System            bool
			Disks             []string
		}
	}
	Disks struct {
		Problem string
		Values  []struct {
			ID, Kind, Serial string
			Size             uint64
		}
	}
	Health struct {
		Problem string
		Values  map[string]struct {
			Problem         string
			Failing         bool
			Temp, TempLimit int
		}
	}
	Memory struct {
		Problem string
		Values  struct{ Total, Used, Free uint64 }
	}
	Apps struct {
		Problem string
		Values  []app
	}
	Machines struct{ Problem string }
	Jobs     struct {
		Problem string
		Values  []job
	}
	Services struct {
		Problem string
		Values  []string
	}
}

type app struct {
	ID, State  string
	Tries      int
	Memory     uint64
	Ports      []int
	Containers []string
}

type job struct {
	ID, Unit, Name, Result, Timer string
	End, Next                     time.Time
	Every                         int64
}

const asPanel = "sudo runuser -u knurlos -- curl -sS --max-time 15 --unix-socket /run/knurlos-helper.sock http://helper"

func (v *VM) look() (f facts) {
	v.t.Helper()
	text := v.must(asPanel + "/look")
	if err := json.Unmarshal([]byte(text), &f); err != nil {
		v.t.Fatalf("%v:\n%s", err, text)
	}
	return f
}

// status is the answer of the panel, which asks the helper from its sandbox.
type status struct {
	Now      time.Time
	Findings []struct {
		Key, Light, About string
		Values            map[string]string
	}
	Facts struct {
		Host                                                            string
		Storages, Disks, Health, Memory, Apps, Machines, Jobs, Services struct{ At time.Time }
	}
}

func (v *VM) status() (s status) {
	v.t.Helper()
	text := v.must("sudo knurlos status")
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		v.t.Fatalf("%v:\n%s", err, text)
	}
	return s
}

func (s status) keys() string {
	var keys []string
	for _, f := range s.Findings {
		keys = append(keys, strings.TrimSpace(f.Key+" "+f.About))
	}
	return strings.Join(keys, ", ")
}

func (f facts) app(t *testing.T, id string) app {
	t.Helper()
	i := slices.IndexFunc(f.Apps.Values, func(a app) bool { return a.ID == id })
	if i < 0 {
		t.Fatalf("no app %s in %+v", id, f.Apps)
	}
	return f.Apps.Values[i]
}

func (f facts) job(t *testing.T, id string) job {
	t.Helper()
	i := slices.IndexFunc(f.Jobs.Values, func(j job) bool { return j.ID == id })
	if i < 0 {
		t.Fatalf("no job %s in %+v", id, f.Jobs)
	}
	return f.Jobs.Values[i]
}

// TestLook reads a real server with the real programs of Debian.
func TestLook(t *testing.T) {
	t.Parallel()
	v := server(t, disk{"nvme", 64 << 20, "TEST-1"})
	v.must(`sudo sh -ec '
		unit() { printf "%b" "$2" >/etc/systemd/system/$1; }
		unit good.service "[Unit]\nDescription=Copy of the photos\n[Service]\nType=oneshot\nExecStart=/bin/echo done\n"
		unit good.timer "[Timer]\nOnCalendar=*-*-* 03:30:00\n[Install]\nWantedBy=timers.target\n"
		unit bad.service "[Service]\nType=oneshot\nExecStart=/bin/sh -c \"echo Fatal: no key; exit 3\"\n"
		unit bad.timer "[Timer]\nOnUnitActiveSec=1h\nOnBootSec=1h\n[Install]\nWantedBy=timers.target\n"
		unit new.service "[Service]\nType=oneshot\nExecStart=/bin/true\n"
		unit new.timer "[Timer]\nOnCalendar=weekly\n"
		unit broken.service "[Service]\nExecStart=/bin/false\n"
		systemctl daemon-reload
		systemctl enable --now good.timer bad.timer
		systemctl start good.service broken.service
		systemctl start bad.service || true
		journalctl --sync'`)
	out := v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	before := v.look()

	t.Run("disks", func(t *testing.T) {
		if len(before.Storages.Values) != 1 {
			t.Fatalf("%+v", before.Storages)
		}
		s := before.Storages.Values[0]
		if s.Path != "/" || s.Kind != "ext4" || !s.System || s.ReadOnly || !s.Fixed || s.Used == 0 || s.Free == 0 || s.Spare != 0 || s.Want != 1 || s.Have != 1 || len(s.Disks) != 1 {
			t.Errorf("%+v", s)
		}
		found := 0
		for _, d := range before.Disks.Values {
			if slices.Contains(s.Disks, d.ID) {
				found++
			}
			if d.Serial == "TEST-1" {
				found++
				if h, ok := before.Health.Values[d.ID]; d.Kind != "nvme" || d.Size != 64<<20 || !ok || h.Problem != "" || h.Failing || h.Temp < 10 || h.TempLimit <= h.Temp {
					t.Errorf("%+v %+v", d, h)
				}
			}
		}
		if found != 2 {
			t.Errorf("%+v", before.Disks)
		}
	})
	t.Run("memory, apps and machines", func(t *testing.T) {
		if m := before.Memory.Values; m.Total < 1<<30 || m.Total > 2<<30 || m.Used+m.Free != m.Total || m.Used == 0 {
			t.Errorf("%+v", before.Memory)
		}
		if before.Apps.Problem != "absent" || before.Machines.Problem != "absent" {
			t.Errorf("apps %+v, machines %+v", before.Apps, before.Machines)
		}
	})
	t.Run("jobs", func(t *testing.T) {
		if j := before.job(t, "good.service"); j.Name != "Copy of the photos" || j.Unit != "good.timer" || j.Result != "ok" || j.Timer != "on" || j.Every != (24*time.Hour).Milliseconds() || j.End.IsZero() || !j.Next.After(j.End) {
			t.Errorf("%+v", j)
		}
		if j := before.job(t, "bad.service"); j.Result != "failed" || j.Every != time.Hour.Milliseconds() || j.End.IsZero() {
			t.Errorf("%+v", j)
		}
		if j := before.job(t, "new.service"); j.Result != "never" || j.Timer != "off" {
			t.Errorf("%+v", j)
		}
		if len(before.Jobs.Values) != 3 {
			t.Errorf("the timers of Debian are not jobs: %+v", before.Jobs)
		}
		if s := before.Services; s.Problem != "" || !slices.Contains(s.Values, "broken") || slices.Contains(s.Values, "bad") || slices.Contains(s.Values, "smartmontools") {
			t.Errorf("%+v", s)
		}
	})
	// Two things are wrong on purpose, and nothing else is.
	const wrong = "job.failed job:bad.service, service.failed"
	t.Run("the panel says what is wrong", func(t *testing.T) {
		s := v.status()
		if s.keys() != wrong || s.Facts.Host != "server" {
			t.Errorf("%+v", s)
		}
		phone := v.browser(t, 443)
		phone.want("GET", "/api/server", nil, 401, "signin_needed")
		phone.want("POST", "/api/setup", map[string]string{"code": find(t, setupCode, out), "name": "Ana", "password": password}, 201, "Ana")
		phone.want("GET", "/api/server", nil, 200, `"key":"job.failed"`)
		phone.want("GET", "/api/log?job=bad.service", nil, 200, `"Fatal: no key"`)
		if out, err := v.Run("knurlos status"); err == nil || !strings.Contains(out, "sudo knurlos status") {
			t.Errorf("without root: %v %s", err, out)
		}
	})
	t.Run("the last lines", func(t *testing.T) {
		if out := v.must(asPanel + "'/log?job=bad.service'"); !strings.Contains(out, `"Fatal: no key"`) {
			t.Error(out)
		}
		if out := v.must(asPanel + "'/log?job=ssh.service'"); !strings.Contains(out, "no such") {
			t.Errorf("a service that is not a job: %s", out)
		}
	})
	t.Run("only the panel may ask", func(t *testing.T) {
		connect := `python3 -c 'import socket; socket.socket(socket.AF_UNIX).connect("/run/knurlos-helper.sock")'`
		for _, as := range []string{"", "sudo systemd-run -q --pipe --wait -p User=knurlos-gate -p SupplementaryGroups=knurlos "} {
			if out, err := v.Run(as + connect); err == nil || !strings.Contains(out, "PermissionError") {
				t.Errorf("%q: %v\n%s", as, err, out)
			}
		}
		if out, err := v.Run("sudo systemd-analyze security --no-pager --threshold=50 knurlos-helper.service"); err != nil {
			t.Errorf("the helper can do too much: %v\n%s", err, out)
		} else {
			t.Log(strings.TrimSpace(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:]))
		}
		if log := v.must("sudo journalctl -q --no-pager -o cat _SYSTEMD_UNIT=knurlos-helper.service"); strings.Contains(log, "Fatal") {
			t.Errorf("lines of a job are in our log:\n%s", log)
		}
	})
	t.Run("after a restart, the results are still known", func(t *testing.T) {
		v.must("sudo journalctl --sync && sync")
		v.PowerCut()
		v.Start()
		after := v.look()
		for _, id := range []string{"good.service", "bad.service"} {
			was, is := before.job(t, id), after.job(t, id)
			if d := is.End.Sub(was.End); is.Result != was.Result || d < -2*time.Second || d > 2*time.Second {
				t.Errorf("%+v, before %+v", is, was)
			}
		}
	})
	t.Run("somebody sets the clock", func(t *testing.T) {
		was := v.status() // the helper has values with the old time now
		v.must(`sudo date -s "+3 years"`)
		s := v.status()
		if s.keys() != was.keys() || s.Now.Sub(was.Now) < 3*365*24*time.Hour {
			t.Errorf("%s at %v, before %s at %v", s.keys(), s.Now, was.keys(), was.Now)
		}
		for name, at := range map[string]time.Time{
			"storages": s.Facts.Storages.At, "disks": s.Facts.Disks.At, "health": s.Facts.Health.At, "memory": s.Facts.Memory.At,
			"apps": s.Facts.Apps.At, "machines": s.Facts.Machines.At, "jobs": s.Facts.Jobs.At, "services": s.Facts.Services.At,
		} {
			if age := s.Now.Sub(at); age < 0 || age > 90*time.Second {
				t.Errorf("%s: %v old", name, age)
			}
		}
	})
}
