package storage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"golang.org/x/sys/unix"
)

const carePath = stateDir + "/care.json"
const deferredPath = runtimePath + "/deferred-care.json"
const smartctl = "/usr/sbin/smartctl"

func init() {
	workers["check"] = func(ctx context.Context, p Plan, _ Request) error { _, err := Check(ctx, p); return err }
	observations = append(observations, func(_ context.Context, inv Inventory, s *Summary) {
		if c, err := readCare(inv); err == nil && c.State != "" {
			c.report(s)
		}
	})
}

func readCare(inv Inventory) (careRecord, error) {
	var ids []string
	for _, d := range inv.Disks {
		if d.State == "managed" {
			ids = append(ids, identity(d.ID, d.UUID, d.Number))
		}
	}
	slices.Sort(ids)
	set := identity(ids)
	var c careRecord
	raw, err := os.ReadFile(carePath)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || len(raw) > 32768 || json.Unmarshal(raw, &c) != nil) {
		return careRecord{}, errJournal
	}
	if c.Set != set {
		c = careRecord{Set: set}
	}
	if raw, err := os.ReadFile(deferredPath); err == nil {
		var wait careRecord
		if json.Unmarshal(raw, &wait) == nil && wait.Set == set && wait.At.After(c.At) {
			c = wait
		}
	}
	return c, nil
}

// CareFacts joins the last scrub to the existing disk observation. It never
// probes a device, launches a service or runs a SMART test.
func CareFacts(stores []look.Storage) {
	for i, s := range stores {
		if s.Path != unlock.MountPoint || s.Kind != "btrfs" || s.Problem != "" {
			continue
		}
		raw, err := os.ReadFile(carePath)
		var c careRecord
		if err == nil && len(raw) <= 32768 && json.Unmarshal(raw, &c) == nil {
			stores[i].Care = c.matches(s)
		}
	}
}

func (c *careRecord) save(state, problem string) error {
	c.At, c.State, c.Problem = time.Now().UTC(), state, problem
	b, err := json.Marshal(c)
	path := carePath
	if state == "deferred" {
		path = deferredPath
	}
	if err != nil || file.Save(path, b) != nil {
		return errJournal
	}
	return nil
}
func (c *careRecord) stopped(err error) error {
	state := "failed"
	if errors.Is(err, errAsleep) || errors.Is(err, errPowerUnknown) || errors.Is(err, errAttention) {
		state = "deferred"
	}
	problem := publicProblem(err)
	if errors.Is(err, errAttention) {
		problem = "locked"
	}
	if e := c.save(state, problem); e != nil {
		return e
	}
	return err
}

// A SMART query must never start by probing the contents of a sleeping disk.
// Pass a pinned descriptor with an explicit transport. Ask SAT to stop on
// standby (3) or an unsupported power check (5). Do not infer health from
// missing values. O_NONBLOCK avoids a medium check on open.
func smart(ctx context.Context, d Disk, option string) ([]byte, error) {
	if d.State != "managed" || !kernelName.MatchString(d.Device) {
		return nil, errBinding
	}
	f, err := os.OpenFile("/dev/"+d.Device, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errBinding
	}
	defer f.Close()
	if !sameBlock(ctx, d, f) {
		return nil, errBinding
	}
	device := "sat"
	if strings.HasPrefix(d.Device, "nvme") {
		device = "nvme"
		name := d.Device
		if d.Parent != "" {
			name = d.Parent
		}
		b, e := os.ReadFile("/sys/class/block/" + name + "/device/power/runtime_status")
		if e != nil || strings.TrimSpace(string(b)) != "active" {
			return nil, errPowerUnknown
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	data, err := careCommand(ctx, f, smartctl, "--json", "--nocheck=standby,3,5", "--device="+device, option, volumeFD)
	if err = powerResult(statusCode(err), data); err != nil {
		return nil, err
	}
	if !blockMatches(f, d) {
		return nil, errBinding
	}
	return data, nil
}

func statusCode(err error) int {
	if err == nil {
		return 0
	}
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

// The foreground scrub can take hours. Keep it in the service's cgroup
// with the approved job context, not the short probe timeout.
func careCommand(ctx context.Context, f *os.File, tool string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.ExtraFiles = []*os.File{f}
	cmd.SysProcAttr = &unix.SysProcAttr{Pdeathsig: unix.SIGKILL}
	cmd.WaitDelay = time.Second
	var out boundedText
	cmd.Stdout = &out
	err := cmd.Run()
	return out.buffer.Bytes(), err
}

func awakeMembers(ctx context.Context, p Plan, c *careRecord) (unlock.Plan, error) {
	active, err := verifiedOpen(ctx)
	if err != nil {
		return active, err
	}
	if !matchesManaged(p, active) {
		return active, errBinding
	}
	for _, d := range p.Disks {
		c.Member = d.Number
		if _, err = smart(ctx, d, "--info"); err != nil {
			return active, err
		}
	}
	c.Member = 0
	return active, nil
}

func scrub(ctx context.Context, p Plan, c *careRecord) error {
	active, err := awakeMembers(ctx, p, c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(unlock.MountPoint, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return errBinding
	}
	defer f.Close()
	var st unix.Statfs_t
	if unix.Fstatfs(int(f.Fd()), &st) != nil || st.Type != unix.BTRFS_SUPER_MAGIC || st.Flags&unix.ST_RDONLY != 0 {
		return errBinding
	}
	curr, err := verifiedOpen(ctx)
	if err != nil || !matchesManaged(p, curr) || curr.Config.Filesystem != active.Config.Filesystem {
		return errBinding
	}
	c.Filesystem = active.Config.Filesystem
	c.File = "running"
	if err := c.save("running", ""); err != nil {
		return err
	}
	if ctx.Value(stepKey{}) != nil {
		if err := beforeWrite(ctx, "scrub", 0, 0); err != nil {
			return err
		}
	}
	out, err := careCommand(ctx, f, btrfs, "scrub", "start", "-B", "-R", volumeFD)
	n, err := scrubResult(statusCode(err), out)
	if errors.Is(err, errDamage) {
		c.Damage = true
	}
	if err != nil {
		c.File = "failed"
		return err
	}
	curr, err = verifiedOpen(ctx)
	if err != nil || !matchesManaged(p, curr) || curr.Config.Filesystem != active.Config.Filesystem {
		c.File = "failed"
		return errVerifyScrub
	}
	c.Repaired, c.File, c.Damage = n, "complete", false
	for _, st := range mustStores(ctx) {
		if st.ID == c.Filesystem && st.Path == unlock.MountPoint && st.Problem == "" {
			c.recordCounters(st, n)
			break
		}
	}
	return nil
}

// Check uses the existing worker's lock. A manual file check cannot satisfy
// a paper challenge or change the date of the last scheduled check.
func Check(ctx context.Context, p Plan) (Receipt, error) {
	op, _ := ctx.Value(stepKey{}).(*operation)
	if op == nil || p.Intent.Action != "check" {
		return Receipt{}, errBad
	}
	c, err := readCare(Inventory{Disks: p.Disks})
	if err != nil {
		return Receipt{}, err
	}
	if err = scrub(ctx, p, &c); err != nil {
		return Receipt{}, c.stopped(err)
	}
	if err = checkpoint(ctx, "verifying", "verify", 0, 99); err != nil {
		return Receipt{}, err
	}
	return op.current, c.save("complete", "")
}

func verifyRecovery(ctx context.Context, p Plan, c *careRecord) error {
	devices, err := verifiedDevices(ctx, p)
	if err != nil {
		return err
	}
	defer closeAll(devices)
	paper, err := currentKey()
	if err != nil {
		return err
	}
	defer clear(paper)
	for i, f := range devices {
		c.Member = p.Disks[i].Number
		if !blockMatches(f, p.Disks[i]) {
			return errBinding
		}
		if err = verifyKey(ctx, f, paper, -1); err != nil {
			return errors.New("recovery_failed")
		}
	}
	c.Member = 0
	return nil
}

func readSelfTests(ctx context.Context, p Plan, c *careRecord) error {
	if c.Self != "started" && c.Self != "unknown" {
		return nil
	}
	result := "complete"
	for _, d := range p.Disks {
		c.Member = d.Number
		raw, err := smart(ctx, d, "--log=selftest")
		if err != nil {
			return err
		}
		_, state := selfResult(raw, c.Previous[d.Number])
		if state == "failed" {
			c.Self = state
			return errSmart
		}
		if state != "complete" {
			result = state
		}
	}
	c.Self = result
	c.Member = 0
	return nil
}

func scheduled(ctx context.Context, p Plan, c *careRecord, task string) error {
	if task == "check" {
		return scrub(ctx, p, c)
	}
	active, err := awakeMembers(ctx, p, c)
	if err != nil {
		return err
	}
	if err := c.save("running", ""); err != nil {
		return err
	}
	switch task {
	case "settings":
		if err = readSelfTests(ctx, p, c); err != nil {
			return err
		}
		if active.Config.Recovery == "groups" {
			return SaveSettings(ctx, Plan{})
		}
	case "keycheck":
		if active.Config.Recovery != "groups" {
			return nil
		}
		c.Recovery = "failed"
		if err = verifyRecovery(ctx, p, c); err != nil {
			return err
		}
		c.Recovery, c.KeyAt = "complete", time.Now().UTC()
	case "selftest":
		// The disk runs its own test after smartctl exits. An accepted request
		// alone is not evidence that the disk passed.
		c.Previous = map[int]string{}
		for _, d := range p.Disks {
			c.Member = d.Number
			raw, e := smart(ctx, d, "--log=selftest")
			if e != nil {
				return e
			}
			c.Previous[d.Number], _ = selfResult(raw, "")
		}
		for _, d := range p.Disks {
			c.Member = d.Number
			if _, err = smart(ctx, d, "--test=short"); err != nil {
				c.Self = "failed"
				return err
			}
		}
		c.Member = 0
		c.Self, c.SelfAt = "started", time.Now().UTC()
	default:
		return errBad
	}
	return nil
}

// RunCare executes one nightly pass, in a separate service. It uses the same
// process lock as manual disk operations and unlock. Routine deferrals do
// not make systemd report service failures or send owner alerts.
func RunCare(ctx context.Context) error {
	lock, err := jobs.acquire()
	if errors.Is(err, errWorking) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	last, err := jobs.latest()
	if err != nil {
		return err
	}
	if last != nil && (last.Phase == "needs_review" || last.Phase == "paused") {
		return nil
	}
	inv, err := Scan(ctx, "/")
	if err != nil {
		return err
	}
	c, err := readCare(inv)
	if err != nil {
		return err
	}
	p := Plan{}
	for _, d := range inv.Disks {
		if d.State == "managed" {
			p.Disks = append(p.Disks, d)
		}
	}
	for _, in := range Due(time.Now().UTC(), inv, c.Last) {
		if err := scheduled(ctx, p, &c, in.Action); err != nil {
			if e := c.stopped(err); e == errJournal || c.State != "deferred" {
				return e
			}
			return nil
		}
		c.mark(in.Action, time.Now().UTC())
		if err = c.save("complete", ""); err != nil {
			return err
		}
	}
	return nil
}
