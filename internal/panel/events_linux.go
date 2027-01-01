package panel

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"syscall"
)

// Directory events carry only a reason to read again. Never trust a file
// name or a service start as evidence that a job or mount succeeded.
func watchSources(ctx context.Context, out chan<- string) {
	events, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return
	}
	defer syscall.Close(events)
	names := map[int]string{}
	add := func(path string) {
		wd, err := syscall.InotifyAddWatch(events, path, syscall.IN_CREATE|syscall.IN_DELETE|syscall.IN_MOVED_TO|syscall.IN_MOVED_FROM|syscall.IN_CLOSE_WRITE|syscall.IN_ONLYDIR|syscall.IN_DONT_FOLLOW)
		if err == nil {
			names[wd] = path
		}
	}
	for _, path := range []string{"/run/udev/data", "/run/systemd/units", "/etc/systemd/system", "/var/lib", "/var/lib/knurlos-jobs", "/var/lib/smartmontools"} {
		add(path)
	}
	// A mount or unmount changes poll priority on mountinfo. Both this and
	// inotify sleep in the kernel until a change or cancellation.
	ep, err := syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		return
	}
	defer syscall.Close(ep)
	watch := func(fd int, mask uint32) error {
		return syscall.EpollCtl(ep, syscall.EPOLL_CTL_ADD, fd, &syscall.EpollEvent{Events: mask, Fd: int32(fd)})
	}
	r, w, err := os.Pipe()
	if err != nil {
		return
	}
	defer r.Close()
	defer w.Close()
	done := context.AfterFunc(ctx, func() { w.Close() })
	defer done()
	if watch(events, syscall.EPOLLIN) != nil || watch(int(r.Fd()), syscall.EPOLLIN) != nil {
		return
	}
	// Each poll of this descriptor consumes the kernel's mount change
	// marker. os.Open also registers it with Go's network poller, which
	// can consume EPOLLERR before our EPOLLPRI handler sees the event.
	if fd, err := syscall.Open("/proc/self/mountinfo", syscall.O_RDONLY|syscall.O_CLOEXEC, 0); err == nil {
		defer syscall.Close(fd)
		_ = watch(fd, syscall.EPOLLPRI)
	}
	var ready [3]syscall.EpollEvent
	var buf [8192]byte
	for ctx.Err() == nil {
		n, err := syscall.EpollWait(ep, ready[:], -1)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil || ctx.Err() != nil {
			return
		}
		changes := map[string]bool{}
		for _, event := range ready[:n] {
			if int(event.Fd) != events {
				changes["disks"] = true
				continue
			}
			count, _ := syscall.Read(events, buf[:])
			for pos := 0; pos+16 <= count; {
				header := buf[pos : pos+16]
				wd := int(int32(binary.NativeEndian.Uint32(header)))
				size := int(binary.NativeEndian.Uint32(header[12:]))
				pos += 16
				if pos+size > count {
					break
				}
				name := string(bytes.TrimRight(buf[pos:pos+size], "\x00"))
				pos += size
				if wd == -1 {
					changes["all"] = true
					continue
				}
				dir := names[wd]
				kind := sourceOf(dir, name)
				if kind != "" {
					changes[kind] = true
					if dir == "/var/lib" {
						add(dir + "/" + name)
					}
				}
			}
		}
		for kind := range changes {
			select {
			case out <- kind:
			case <-ctx.Done():
				return
			}
		}
	}
}
