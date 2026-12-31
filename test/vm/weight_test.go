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

const memoryLimit = 60 << 20 // bytes, both services together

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

// TestWeight measures what KnurlOS uses when nobody uses it. MEASURE=1m makes a
// fast try, but the real number needs 10 minutes.
func TestWeight(t *testing.T) {
	measure, err := time.ParseDuration(cmp.Or(os.Getenv("MEASURE"), "10m"))
	if err != nil {
		t.Fatal(err)
	}
	v := server(t)
	out := v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	v.must("sudo systemctl set-property --runtime knurlos.slice IOAccounting=yes")
	disk := func() (read, write int) {
		text := v.must("cat " + slice + "io.stat")
		return number(t, `rbytes=(\d+)`, text), number(t, `wbytes=(\d+)`, text)
	}
	processor := func() time.Duration {
		n := number(t, `(?m)^usage_usec (\d+)`, v.must("cat "+slice+"cpu.stat"))
		if n == 0 {
			t.Fatal("the meter of the processor does not work")
		}
		return time.Duration(n) * time.Microsecond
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
	used := processor()
	from := strings.TrimSpace(v.must("date +%s"))
	time.Sleep(measure)
	used = processor() - used
	readNow, writeNow := disk()
	memory := 0
	for _, service := range []string{"knurlos-panel", "knurlos-gate"} {
		rollup := v.must("sudo cat /proc/$(systemctl show -P MainPID " + service + ")/smaps_rollup")
		n := number(t, `(?m)^Pss: +(\d+) kB`, rollup) << 10
		if n == 0 {
			t.Fatalf("no memory of %s in:\n%s", service, rollup)
		}
		t.Logf("memory of %s: %.1f MB, without the program itself %.1f MB", service, float64(n)/(1<<20), float64(number(t, `(?m)^Pss_Anon: +(\d+) kB`, rollup))/(1<<10))
		memory += n
	}

	t.Logf("memory: %.1f MB of %d MB", float64(memory)/(1<<20), memoryLimit>>20)
	t.Logf("processor: %.3f s in %s, that is %.3f %% of one core", used.Seconds(), measure, 100*used.Seconds()/measure.Seconds())
	t.Logf("disk: %d bytes read, %d bytes written", readNow-read, writeNow-write)
	if memory >= memoryLimit {
		t.Error("too much memory")
	}
	if used >= measure/100 {
		t.Error("too much of the processor")
	}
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
