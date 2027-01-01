package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sampleUUID = "fa202010-0000-4332-8111-abcabcabcabc"
	linuxData  = "0fc63daf-8483-4772-8e79-3d69d8477de4"
	rootMount  = "20 1 8:1 / / rw,relatime - ext4 /dev/sda1 rw\n"
)

func diskFile(t *testing.T, root, path, content string) {
	t.Helper()
	p := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func diskFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	diskFile(t, root, "proc/sys/kernel/random/boot_id", sampleUUID)
	diskFile(t, root, "proc/1/mountinfo", rootMount)
	diskFile(t, root, "proc/swaps", "Filename Type Size Used Priority\n")
	diskFile(t, root, "etc/fstab", "")
	for i, name := range []string{"sda", "sdb", "sdc", "sdd"} {
		p := "sys/block/" + name + "/"
		diskFile(t, root, p+"device/identity", "")
		diskFile(t, root, p+"diskseq", fmt.Sprint(i+1))
		diskFile(t, root, p+"queue/logical_block_size", "512")
		diskFile(t, root, p+"queue/physical_block_size", "4096")
		n := fmt.Sprintf("8:%d", i*16)
		diskNode(t, root, p, n, "5000000")
		props := []string{"ID_PART_TABLE_TYPE=gpt", "ID_FS_TYPE=ext4\nE:ID_FS_UUID=" + sampleUUID, "", "ID_FS_TYPE=zfs_member"}[i]
		diskFile(t, root, "run/udev/data/b"+n, "E:ID_SERIAL_SHORT="+name+"-1234\nE:ID_WWN=wwn-"+name+"\nE:"+props)
	}
	for n := 1; n <= 2; n++ {
		p := fmt.Sprintf("sys/block/sda/sda%d/", n)
		dev := fmt.Sprintf("8:%d", n)
		diskNode(t, root, p, dev, "2000000")
		start := fmt.Sprint(2048 + (n-1)*2000000)
		diskFile(t, root, p+"start", start)
		diskFile(t, root, p+"partition", fmt.Sprint(n))
		diskFile(t, root, "run/udev/data/b"+dev, fmt.Sprintf("E:ID_PART_ENTRY_UUID=fa202010-0000-4332-8111-abcabcabcab%d\nE:ID_PART_ENTRY_TYPE=%s\nE:ID_PART_ENTRY_SCHEME=gpt\nE:ID_PART_ENTRY_DISK=8:0\nE:ID_PART_ENTRY_NUMBER=%d\nE:ID_PART_ENTRY_SIZE=2000000\nE:ID_PART_ENTRY_OFFSET=%s\n", n, linuxData, n, start))
	}
	return root
}
func diskNode(t *testing.T, root, p, dev, size string) {
	t.Helper()
	diskFile(t, root, p+"size", size)
	diskFile(t, root, p+"dev", dev)
	diskFile(t, root, p+"ro", "0")
	diskFile(t, root, p+"stat", "1 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0")
	if err := os.MkdirAll(filepath.Join(root, p, "holders"), 0755); err != nil {
		t.Fatal(err)
	}
}
func scanFixture(t *testing.T, root string) (Inventory, map[string]Disk) {
	t.Helper()
	inv, err := Scan(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]Disk{}
	for _, d := range inv.Disks {
		m[d.Device] = d
	}
	return inv, m
}

func TestDiskEligibility(t *testing.T) {
	root := diskFixture(t)
	inv, m := scanFixture(t, root)
	for name, want := range map[string]string{"sda": "excluded", "sda1": "excluded", "sda2": "unknown", "sdb": "kept", "sdc": "unknown", "sdd": "unknown"} {
		if d := m[name]; d.State != want {
			t.Errorf("%s = %+v, want %s", name, d, want)
		}
	}
	if m["sdc"].Reason != "inspect" || m["sda2"].Reason != "inspect" || m["sdd"].Reason == "inspect" {
		t.Fatal(m)
	}
	b := m["sdb"]
	if b.Label != "sdb-1234" || b.Number == 0 || b.UUID != sampleUUID || b.Size != 5000000*512 {
		t.Fatal(b)
	}
	for _, name := range []string{"sda", "sda1", "sdd"} {
		if _, err := Prepare(inv, Intent{Action: "preview", IDs: []string{m[name].ID}, Revision: inv.Revision}); err == nil {
			t.Errorf("preview allowed for %s", name)
		}
	}
	intent := Intent{Action: "preview", IDs: []string{b.ID}, Revision: inv.Revision}
	p, err := Prepare(inv, intent)
	if err != nil || p.ID == "" || p.Expires.IsZero() || len(p.Disks) != 1 {
		t.Fatalf("plan %v %v", p, err)
	}
	data, _ := json.Marshal(p)
	for _, s := range []string{sampleUUID, "8:16", "wwn-", "/dev/", `"device"`, `"serial"`} {
		if strings.Contains(string(data), s) {
			t.Fatalf("leaked %q in %s", s, data)
		}
	}
	for _, in := range []Intent{{Action: "create", IDs: []string{m["sdc"].ID}}, {Action: "keep", IDs: []string{b.ID}, Folders: []string{"../etc"}}, {Action: "preview", IDs: []string{b.ID, b.ID}}, {Action: "mount", IDs: []string{b.ID}}, {Action: "keep", IDs: []string{b.ID}, Units: []string{"x.service"}}} {
		in.Revision = inv.Revision
		if _, err := Prepare(inv, in); err == nil {
			t.Errorf("unsafe intent %#v", in)
		}
	}
}
func TestDiskRevision(t *testing.T) {
	for name, change := range map[string][2]string{
		"partition boundary": {"sys/block/sda/sda2/start", "2000000"},
		"same suffix":        {"run/udev/data/b8:16", "E:ID_SERIAL_SHORT=other-1234\nE:ID_FS_TYPE=ext4\nE:ID_FS_UUID=" + sampleUUID},
		"duplicate uuid":     {"run/udev/data/b8:32", "E:ID_SERIAL_SHORT=other-1234\nE:ID_FS_TYPE=ext4\nE:ID_FS_UUID=" + sampleUUID},
		"holder":             {"sys/block/sdb/holders/dm-8/dev", "253:8"},
		"kernel generation":  {"sys/block/sdb/diskseq", "160"},
		"new boot":           {"proc/sys/kernel/random/boot_id", "77777777-1111-2222-3333-444444444444"},
		"mounted":            {"proc/1/mountinfo", rootMount + "21 20 8:16 / /media rw - ext4 /dev/sdb rw\n"},
		"swap":               {"proc/swaps", "Filename Type Size Used Priority\n/dev/sdb partition 100 0 -1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := diskFixture(t)
			before, a := scanFixture(t, root)
			stable, _ := scanFixture(t, root)
			if before.Revision == "" || before.Revision != stable.Revision {
				t.Fatal("unstable revision")
			}
			in := Intent{Action: "preview", IDs: []string{a["sdb"].ID}, Revision: before.Revision}
			diskFile(t, root, change[0], change[1])
			after, b := scanFixture(t, root)
			if _, err := Prepare(after, in); err == nil || after.Revision == before.Revision {
				t.Fatal("unchanged plan")
			}
			switch name {
			case "partition boundary":
				if b["sda2"].State != "excluded" {
					t.Fatal("overlap", b)
				}
			case "duplicate uuid", "holder", "mounted", "swap":
				in.Revision = after.Revision
				if _, err := Prepare(after, in); err == nil {
					t.Fatal("unsafe selection", b)
				}
			}
		})
	}
}

func TestDiskCandidateProof(t *testing.T) {
	root := diskFixture(t)
	_, m := scanFixture(t, root)
	for _, n := range []string{"sdc", "sda2"} {
		d := m[n]
		diskFile(t, root, candidatePath+"/blank-"+d.ID, d.binding)
	}
	inv, m := scanFixture(t, root)
	if m["sdc"].State != "blank" || m["sda2"].State != "blank" {
		t.Fatal(m)
	}
	// Routine system writes must not invalidate a disjoint data partition.
	const wrote = "1 0 0 0 3 0 24 0 0 0 0 0 0 0 0 0 0"
	diskFile(t, root, "sys/block/sda/stat", wrote)
	diskFile(t, root, "sys/block/sda/sda1/stat", wrote)
	stable, again := scanFixture(t, root)
	if stable.Revision != inv.Revision || again["sda2"].State != "blank" {
		t.Fatal("system writes changed the data plan")
	}
	diskFile(t, root, "sys/block/sdc/stat", wrote)
	changed, now := scanFixture(t, root)
	if changed.Revision == stable.Revision || now["sdc"].State != "unknown" {
		t.Fatal("write did not invalidate blank evidence")
	}
	if _, err := Prepare(changed, Intent{Action: "create", Revision: changed.Revision, IDs: []string{now["sdc"].ID}, Copies: 1}); err == nil {
		t.Fatal("unsafe erase")
	}
}

func TestDiskManagedRevision(t *testing.T) {
	root := diskFixture(t)
	diskFile(t, root, "run/udev/data/b8:16", "E:ID_SERIAL_SHORT=sdb-1234\nE:ID_FS_TYPE=crypto_LUKS\nE:ID_FS_UUID="+sampleUUID)
	diskFile(t, root, "sys/block/sdb/holders/dm-0/dev", "253:0")
	diskFile(t, root, "etc/knurlos/disks.json", fmt.Sprintf(`{"filesystem":"11111111-2222-3333-4444-555555555555","members":[{"number":3,"serial":"sdb-1234","uuid":%q}]}`, sampleUUID))
	inv, m := scanFixture(t, root)
	if d := m["sdb"]; d.State != "managed" || d.Number != 3 {
		t.Fatal(d)
	}
	diskFile(t, root, "sys/block/sdb/stat", "0 0 0 0 7 0 56 0 0 0 0 0")
	stable, _ := scanFixture(t, root)
	if stable.Revision != inv.Revision {
		t.Fatal("active mapper traffic changed a review")
	}
	if m["sdb"].Number == m["sdc"].Number {
		t.Fatal("duplicate visible disk number")
	}
}

func TestDiskMDSelection(t *testing.T) {
	root := diskFixture(t)
	for i := 1; i <= 2; i++ {
		diskFile(t, root, fmt.Sprintf("run/udev/data/b8:%d", i*16), fmt.Sprintf("E:ID_SERIAL_SHORT=member%d\nE:ID_FS_TYPE=linux_raid_member\nE:ID_FS_UUID=%s\nE:ID_FS_UUID_SUB=11111111-0000-0000-0000-00000000000%d\n", i, sampleUUID, i))
	}
	inv, m := scanFixture(t, root)
	in := Intent{Action: "preview", Revision: inv.Revision, IDs: []string{m["sdb"].ID}}
	if _, err := Prepare(inv, in); err == nil {
		t.Fatal("partial set")
	}
	in.IDs = append(in.IDs, m["sdc"].ID)
	if _, err := Prepare(inv, in); err != nil {
		t.Fatal(err)
	}
	diskFile(t, root, "sys/block/sdc/holders/md0/dev", "9:0")
	changed, _ := scanFixture(t, root)
	in.Revision = changed.Revision
	if _, err := Prepare(changed, in); err == nil {
		t.Fatal("active member selected")
	}
}

func TestDiskSystemBackings(t *testing.T) {
	for scenario, fact := range map[string]string{
		"mapped root": "31 21 253:0 / / rw - ext4 /dev/mapper/root rw\n",
		"mapped swap": "swap",
		"label boot":  "boot",
	} {
		t.Run(scenario, func(t *testing.T) {
			root := diskFixture(t)
			diskFile(t, root, "run/udev/data/b8:16", "E:ID_SERIAL_SHORT=sdb-1234\nE:ID_FS_TYPE=crypto_LUKS\nE:ID_FS_UUID="+sampleUUID+"\nE:ID_FS_LABEL=BOOT")
			diskFile(t, root, "etc/knurlos/disks.json", fmt.Sprintf(`{"filesystem":"%s","members":[{"number":3,"serial":"sdb-1234","uuid":"%s"}]}`, sampleUUID, sampleUUID))
			if fact == "boot" {
				diskFile(t, root, "etc/fstab", "LABEL=BOOT /boot ext4 defaults 0 2")
			} else {
				diskFile(t, root, "sys/block/sdb/holders/dm-0/dev", "253:0")
				diskFile(t, root, "sys/block/dm-0/dev", "253:0")
				if fact == "swap" {
					diskFile(t, root, "proc/swaps", "Filename Type Size Used Priority\n/dev/dm-0 partition 2048 1 -2\n")
				} else {
					diskFile(t, root, "proc/1/mountinfo", fact)
				}
			}
			_, m := scanFixture(t, root)
			if d := m["sdb"]; d.State != "excluded" || d.Reason != "system" {
				t.Fatal(d)
			}
		})
	}
}

func TestDiskDuplicateWWN(t *testing.T) {
	root := diskFixture(t)
	diskFile(t, root, "run/udev/data/b8:32", "E:ID_SERIAL_SHORT=SECOND\nE:ID_WWN=wwn-sdb")
	_, m := scanFixture(t, root)
	if m["sdb"].State != "excluded" || m["sdc"].State != "excluded" {
		t.Fatal("ambiguous WWN")
	}
}

func TestDiskFlushWithoutWrite(t *testing.T) {
	root := diskFixture(t)
	const path = "sys/block/sdb/stat"
	diskFile(t, root, path, "8800 0 4210321 11642 220 12 136292 131 0 7020 11851 2 0 4194304 0 13 76")
	before, _ := scanFixture(t, root)
	// xfs_repair -n can submit a flush (one request, zero sectors).
	diskFile(t, root, path, "9000 0 4321200 12001 221 12 136292 137 0 7228 12200 2 0 4194304 0 14 82")
	after, _ := scanFixture(t, root)
	if before.Revision != after.Revision {
		t.Fatal("a flush changed disk identity")
	}
	diskFile(t, root, path, "9000 0 4321200 12001 221 12 136293 137 0 7228 12200 2 0 4194304 0 14 82")
	changed, _ := scanFixture(t, root)
	if changed.Revision == after.Revision {
		t.Fatal("one sector write missed")
	}
}

func TestDiskRegistrationEvidence(t *testing.T) {
	root := diskFixture(t)
	diskFile(t, root, "etc/knurlos/disks.json", fmt.Sprintf(`{"filesystem":"%s","members":[{"number":3,"serial":"sdb-1234","uuid":"%s"}],"units":["../../bad.service"]}`, sampleUUID, sampleUUID))
	if _, err := Scan(t.Context(), root); err == nil {
		t.Fatal("unsafe registration changed eligibility")
	}
}

func TestDiskMissingLabelCollision(t *testing.T) {
	root := diskFixture(t)
	diskFile(t, root, "run/udev/data/b8:16", "E:ID_SERIAL_SHORT=spare-7654")
	diskFile(t, root, "etc/knurlos/disks.json", fmt.Sprintf(`{"filesystem":"%s","members":[{"number":2,"serial":"absent-7654","uuid":"11111111-2222-3333-4444-555555555555"}]}`, sampleUUID))
	_, m := scanFixture(t, root)
	if d := m["sdb"]; d.Label != "spare-7654" || d.Number == 2 {
		t.Fatal("ambiguous replacement", d)
	}
}
