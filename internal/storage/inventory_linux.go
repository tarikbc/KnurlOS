package storage

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func blockMatches(f *os.File, d Disk) bool {
	var st unix.Stat_t
	fd := int(f.Fd())
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFBLK ||
		fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev)) != d.MajorMinor {
		return false
	}
	seq, err := unix.IoctlGetUint64(fd, unix.BLKGETDISKSEQ)
	if err != nil || seq != d.DiskSeq {
		return false
	}
	size, err := unix.IoctlGetUint64(fd, unix.BLKGETSIZE64)
	return err == nil && size == d.Size
}

func sameBlock(ctx context.Context, d Disk, f *os.File) bool {
	if !blockMatches(f, d) {
		return false
	}
	inv, err := Scan(ctx, "/")
	if err != nil {
		return false
	}
	for _, fresh := range inv.Disks {
		if fresh.ID == d.ID && fresh.Device == d.Device && fresh.binding == d.binding && fresh.State == d.State && fresh.Reason == d.Reason {
			return blockMatches(f, d)
		}
	}
	return false
}

// Pin verifies that the kernel can grant exclusive access now. Drop only the
// short exclusive descriptor: cryptsetup and mount must take their own claim.
// Hold the other descriptor open and pass it to the tool as /proc/self/fd/3.
// No user-space check can reserve a device against another privileged writer.
func Pin(d Disk) (*os.File, error) {
	if d.binding == "" || !kernelName.MatchString(d.Device) || d.State == "excluded" || d.State == "busy" || d.State == "unknown" && d.Reason != "inspect" {
		return nil, errBinding
	}
	const flags = unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW
	path := "/dev/" + d.Device
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, errBinding
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !sameBlock(ctx, d, f) {
		f.Close()
		return nil, errBinding
	}
	exclusive, err := os.OpenFile(path, flags|unix.O_EXCL, 0)
	if err != nil {
		f.Close()
		return nil, errWorking
	}
	valid := blockMatches(exclusive, d)
	exclusive.Close()
	if valid && (d.State == "blank" || d.State == "kept" && d.Format != memberFormat) {
		// A stale udev cache must never turn an unknown or conflicting signature
		// into an erasure target. Repeat the explicit probe on this descriptor.
		if _, err := probeVolume(ctx, f, d); err != nil {
			f.Close()
			return nil, err
		}
		valid = sameBlock(ctx, d, f)
	}
	if !valid {
		f.Close()
		return nil, errBinding
	}
	return f, nil
}

// PinManaged verifies the exact registered LUKS member without claiming
// exclusivity from its own existing device mapper holder.
func PinManaged(ctx context.Context, d Disk) (*os.File, error) {
	if d.State != "managed" || d.Format != "crypto_LUKS" || d.binding == "" || !kernelName.MatchString(d.Device) {
		return nil, errBinding
	}
	f, err := os.OpenFile("/dev/"+d.Device, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errBinding
	}
	if !sameBlock(ctx, d, f) {
		f.Close()
		return nil, errBinding
	}
	if _, err := probeVolume(ctx, f, d); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
