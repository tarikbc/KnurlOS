package look

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// btrfsDevInfo is struct btrfs_ioctl_dev_info_args of the kernel. It is 4096 bytes.
type btrfsDevInfo struct {
	id     uint64
	uuid   [16]byte
	used   uint64
	total  uint64
	unused [379]uint64
	path   [1024]byte
}

var _ = [1]struct{}{}[unsafe.Sizeof(btrfsDevInfo{})-4096] // it does not build with another size

// btrfsInfo is struct btrfs_ioctl_fs_info_args. It is 1024 bytes.
type btrfsInfo struct {
	most, devices uint64
	id            [16]byte
	unused        [124]uint64
}

var _ = [1]struct{}{}[unsafe.Sizeof(btrfsInfo{})-1024]

const btrfsIoctlInfo = 2<<30 | 1024<<16 | 0x94<<8 | 31 // _IOR(0x94, 31, struct btrfs_ioctl_fs_info_args)

const btrfsIoctlDevInfo = 3<<30 | 4096<<16 | 0x94<<8 | 30 // _IOWR(0x94, 30, struct btrfs_ioctl_dev_info_args)

// askBtrfsDevice asks the kernel for the device with this number. The files in
// /sys give the faults of a device, but not its name.
func askBtrfsDevice(path string, id uint64) string {
	info := btrfsDevInfo{id: id}
	if !askBtrfs(path, btrfsIoctlDevInfo, unsafe.Pointer(&info)) {
		return ""
	}
	name, _, _ := bytes.Cut(info.path[:], []byte{0})
	return string(name)
}

// askBtrfsID asks the kernel for the UUID of the Btrfs at this path.
func askBtrfsID(path string) string {
	var info btrfsInfo
	if !askBtrfs(path, btrfsIoctlInfo, unsafe.Pointer(&info)) {
		return ""
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", info.id[:4], info.id[4:6], info.id[6:8], info.id[8:10], info.id[10:])
}

func askBtrfs(path string, question uintptr, answer unsafe.Pointer) bool {
	folder, err := os.Open(path)
	if err != nil {
		return false
	}
	defer folder.Close()
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, folder.Fd(), question, uintptr(answer))
	return errno == 0
}
