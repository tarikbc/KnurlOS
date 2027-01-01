package vm

import (
	"cmp"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The limits: nobody looks, and a page is open. The memory is of all our services
// together, the processor is a part of one core.
const (
	memoryLimit, openMemoryLimit       = 60 << 20, 100 << 20
	processorLimit, openProcessorLimit = .01, .03
)

const slice = "/sys/fs/cgroup/knurlos.slice/"

// number adds all numbers that the form finds.
func number(t *testing.T, form, text string) (sum int) {
	t.Helper()
	for _, m := range regexp.MustCompile(form).FindAllStringSubmatch(text, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatal(err)
		}
		sum += n
	}
	return sum
}

// measureTime is how long to look. MEASURE=1m makes a fast try, but the real number
// needs 10 minutes.
func measureTime(t *testing.T) time.Duration {
	t.Helper()
	d, err := time.ParseDuration(cmp.Or(os.Getenv("MEASURE"), "10m"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// processor is what all our programs used since the start, also those that ended.
func (v *VM) processor() time.Duration {
	v.t.Helper()
	n := number(v.t, `(?m)^usage_usec (\d+)`, v.must("cat "+slice+"cpu.stat"))
	if n == 0 {
		v.t.Fatal("the meter of the processor does not work")
	}
	return time.Duration(n) * time.Microsecond
}

// memory is what our services use, with their part of what they share.
func (v *VM) memory(services ...string) (sum int) {
	v.t.Helper()
	for _, service := range services {
		rollup := v.must("sudo cat /proc/$(systemctl show -P MainPID " + service + ")/smaps_rollup")
		n := number(v.t, `(?m)^Pss: +(\d+) kB`, rollup) << 10
		if n == 0 {
			v.t.Fatalf("no memory of %s in:\n%s", service, rollup)
		}
		v.t.Logf("memory of %s: %.1f MB, without the program itself %.1f MB", service, float64(n)/(1<<20), float64(number(v.t, `(?m)^Pss_Anon: +(\d+) kB`, rollup))/(1<<10))
		sum += n
	}
	return sum
}

func (v *VM) limits(memory, memoryLimit int, used, measure time.Duration, processorLimit float64) {
	v.t.Helper()
	part := used.Seconds() / measure.Seconds()
	v.t.Logf("memory: %.1f MB of %d MB", float64(memory)/(1<<20), memoryLimit>>20)
	v.t.Logf("processor: %.3f s in %s, that is %.3f %% of one core", used.Seconds(), measure.Round(time.Second), 100*part)
	if memory >= memoryLimit {
		v.t.Error("too much memory")
	}
	if part >= processorLimit {
		v.t.Error("too much of the processor")
	}
}

// TestWeight measures what KnurlOS uses when nobody uses it.
func TestWeight(t *testing.T) {
	t.Parallel()
	measure := measureTime(t)
	v := server(t)
	out := v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	v.must("sudo systemctl set-property --runtime knurlos.slice IOAccounting=yes")
	disk := func() (read, write int) {
		text := v.must("cat " + slice + "io.stat")
		return number(t, `rbytes=(\d+)`, text), number(t, `wbytes=(\d+)`, text)
	}
	phone := v.browser(t, 443)
	phone.want("GET", "/", nil, 200, "KnurlOS")
	phone.want("POST", "/api/setup", map[string]string{"code": find(t, setupCode, out), "name": "Ana", "password": password}, 201, "Ana")
	phone.want("POST", "/api/signin", map[string]string{"name": "Ana", "password": password}, 200, "Ana")
	phone.wantPerson("Ana")
	if _, write := disk(); write == 0 {
		t.Fatal("the meter of the disk does not work: the new account wrote nothing")
	}

	v.look() // so the helper runs, and has to end by itself
	time.Sleep(measure / 5)
	read, write := disk()
	used := v.processor()
	from := strings.TrimSpace(v.must("date +%s"))
	time.Sleep(measure)
	used = v.processor() - used
	readNow, writeNow := disk()
	v.limits(v.memory("knurlos-panel", "knurlos-gate"), memoryLimit, used, measure, processorLimit)
	t.Logf("disk: %d bytes read, %d bytes written", readNow-read, writeNow-write)
	if readNow != read || writeNow != write {
		t.Error("the disk cannot sleep")
	}
	// The helper ends one time after the last question, and systemd writes this.
	const ends = "knurlos-helper.service: Deactivated successfully."
	log := strings.TrimSpace(v.must("sudo journalctl -q --no-pager -u 'knurlos*' --since @" + from))
	if lines := strings.Split(log, "\n"); log != "" && (len(lines) > 1 || !strings.HasSuffix(lines[0], ends)) {
		t.Errorf("the log also wakes the disk:\n%s", log)
	}
	if out, _ := v.Run("pgrep -af '^/usr/bin/knurlos helper'"); measure > 6*time.Minute && out != "" {
		t.Errorf("the helper still runs, but nobody asked for %s:\n%s", measure, out)
	}
	phone.wantPerson("Ana") // all this time it was ready
}

// TestWeightOpen measures the same while a page is open, on a server with a RAID
// and apps. The page asks each 10 seconds.
func TestWeightOpen(t *testing.T) {
	t.Parallel()
	measure := measureTime(t) / 2
	v := home(t)
	code := find(t, setupCode, v.must("sudo knurlos welcome"))
	phone := v.browser(t, 443)
	phone.want("POST", "/api/setup", map[string]string{"code": code, "name": "Ana", "password": password}, 201, "Ana")
	ask := func(d time.Duration) (looks int) {
		for end := time.Now().Add(d); time.Now().Before(end); looks++ {
			next := time.Now().Add(10 * time.Second)
			phone.want("GET", "/api/server", nil, 200, `"findings":[]`)
			time.Sleep(time.Until(next))
		}
		return looks
	}
	ask(30 * time.Second)
	saved := func() string { return v.must(`sudo sh -c "stat -c '%n %s %y' /var/lib/knurlos/panel.db*"`) }
	before := saved()
	used, begin := v.processor(), time.Now()
	looks := ask(measure)
	used, measure = v.processor()-used, time.Since(begin)
	t.Logf("%d looks", looks)
	if now := saved(); now != before {
		t.Errorf("nothing is new, and the panel saves it:\n%s\nbefore:\n%s", now, before)
	}
	v.limits(v.memory("knurlos-panel", "knurlos-gate", "knurlos-helper"), openMemoryLimit, used, measure, openProcessorLimit)
}
