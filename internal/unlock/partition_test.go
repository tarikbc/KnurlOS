package unlock

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One GPT data partition on the system disk. Match the kernel's offset and
// size with udev's independent observations for every partition.
func registeredPartition(t *testing.T) string {
	t.Helper()
	root, _, config := layout(t, 1)
	put(t, root, "etc/knurlos/disks.json", strings.Replace(config, `"serial":"TEST-1"`, fmt.Sprintf(`"serial":"TEST-1","partUUID":"%s","start":4096,"sectors":16384`, id(4)), 1))
	put(t, root, "lsblk", fmt.Sprintf(`{"blockdevices":[{"name":"sdb","kname":"sdb","serial":"TEST-1","type":"disk","maj:min":"8:16","size":10485760,"children":[{"name":"sdb1","kname":"sdb1","type":"part","maj:min":"8:17","size":1048576,"fstype":"ext4","uuid":"root"},{"name":"sdb2","kname":"sdb2","type":"part","maj:min":"8:18","size":8388608,"fstype":"crypto_LUKS","uuid":"%s"}]}]}`, id(1)))
	put(t, root, "proc/self/mountinfo", "21 11 8:17 / / rw - ext4 /dev/sdb1 rw\n")
	put(t, root, "proc/1/mountinfo", "21 11 8:17 / / rw - ext4 /dev/sdb1 rw\n")
	put(t, root, "proc/swaps", "Filename Type Size Used Priority\n")
	put(t, root, "sys/block/sda/size", "0")
	put(t, root, "sys/block/sdb/diskseq", "4")
	put(t, root, "sys/block/sdb/queue/logical_block_size", "512")
	put(t, root, "sys/block/sdb/queue/physical_block_size", "512")
	for i, size := range []int{20480, 2048, 16384} {
		path := "sys/block/sdb"
		attrs := "E:ID_PART_TABLE_TYPE=gpt\nE:ID_SERIAL_SHORT=TEST-1\n"
		if i > 0 {
			path += fmt.Sprintf("/sdb%d", i)
			put(t, root, path+"/partition", fmt.Sprint(i))
			put(t, root, path+"/start", fmt.Sprint(2048*i))
			attrs += fmt.Sprintf("E:ID_PART_ENTRY_UUID=%s\nE:ID_PART_ENTRY_TYPE=0fc63daf-8483-4772-8e79-3d69d8477de4\nE:ID_PART_ENTRY_NUMBER=%d\nE:ID_PART_ENTRY_SIZE=%d\nE:ID_PART_ENTRY_DISK=8:16\nE:ID_PART_ENTRY_SCHEME=gpt\nE:ID_PART_ENTRY_OFFSET=%d\n", id(i+2), i, size, i*2048)
		}
		if i == 2 {
			attrs += "E:ID_FS_TYPE=crypto_LUKS\nE:ID_FS_UUID=" + id(1) + "\n"
		}
		dev := fmt.Sprintf("8:%d", i+16)
		put(t, root, "run/udev/data/b"+dev, attrs)
		put(t, root, path+"/dev", dev)
		put(t, root, path+"/size", fmt.Sprint(size))
		put(t, root, path+"/ro", "0")
		put(t, root, path+"/stat", "1 0 0 0 0 0 0 0 0 0 0")
		if err := os.MkdirAll(filepath.Join(root, path, "holders"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
func TestRegisteredPartition(t *testing.T) {
	root := registeredPartition(t)
	p, err := Discover(t.Context(), root)
	if err != nil || p.State != "closed" || p.Members[0].Volume.Device != "sdb2" {
		t.Fatalf("disjoint GPT partition: %v %v", p, err)
	}
	for path, value := range map[string]string{
		"sys/block/sdb/sdb1/size":             "3000",
		"sys/block/sdb/sdb2/start":            "8192",
		"sys/block/sdb/sdb2/size":             "8192",
		"sys/block/sdb/sdb2/holders/dm-1/dev": "253:1",
		"run/udev/data/b8:18":                 "E:ID_FS_TYPE=crypto_LUKS",
		"proc/1/mountinfo":                    "21 11 8:18 / / rw - ext4 /dev/sdb2 rw\n",
	} {
		root := registeredPartition(t)
		put(t, root, path, value)
		if _, err := Discover(t.Context(), root); err == nil {
			t.Errorf("accepted changed %s", path)
		}
	}
}

func TestMissingMemberLabelCollision(t *testing.T) {
	root, blocks, config := layout(t, 2)
	put(t, root, "lsblk", strings.Replace(strings.Replace(blocks, "TEST-1", "SPARE-5555", 1), id(1), id(7), 1))
	put(t, root, "etc/knurlos/disks.json", strings.Replace(config, "TEST-1", "LOST-5555", 1))
	p, err := Discover(t.Context(), root)
	if err != nil || p.Members[0].State != "missing" || p.Members[0].Label != "LOST-5555" {
		t.Fatal(p, err)
	}
}
