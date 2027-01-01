package look

import (
	"bytes"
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

const btrfsIoctlDevInfo = 3<<30 | 4096<<16 | 0x94<<8 | 30 // _IOWR(0x94, 30, struct btrfs_ioctl_dev_info_args)

// askBtrfsDevice asks the kernel for the device with this number. The files in
// /sys give the faults of a device, but not its name.
func askBtrfsDevice(path string, id uint64) string {
	folder, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer folder.Close()
	info := btrfsDevInfo{id: id}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, folder.Fd(), btrfsIoctlDevInfo, uintptr(unsafe.Pointer(&info))); errno != 0 {
		return ""
	}
	name, _, _ := bytes.Cut(info.path[:], []byte{0})
	return string(name)
}
