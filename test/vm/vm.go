// Package vm starts Debian 13 in a virtual machine, to test the package as a
// person installs it.
package vm

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// images has the folder of the Debian images in the first line, then the SHA-512
// and the name of each image.
//
//go:embed image.txt
var images string

// packages has the folder of the Debian packages in the first line, then the
// SHA-256 and the name of each package.
//
//go:embed packages.txt
var packages string

// VM is a small server: 2 processors, 2 GB of memory. It has no way to the
// internet, but the test can reach it.
type VM struct {
	t          *testing.T
	arch, dir  string
	bootSerial string // optional identity for system partition tests
	overlays   bool   // each data disk has a private qcow2 layer
	ports      map[int]int
	disks      []disk
	power      io.Closer
	off        chan error
}

// disk is one more disk in the machine.
type disk struct {
	kind   string // "sata" or "nvme". Both can say their health
	size   int64
	serial string
}

// Start makes a new machine from the Debian image. It is off.
func Start(t *testing.T, arch string) *VM {
	t.Helper()
	base, err := image(arch)
	if err != nil {
		t.Fatal("the Debian image:", err)
	}
	dir, err := os.MkdirTemp("/tmp", "knurlos-vm") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	v := &VM{t: t, arch: arch, dir: dir, ports: map[int]int{22: 0, 80: 0, 443: 0, 8443: 0}}
	v.tool("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", v.file("key"))
	v.tool("qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", base, v.file("disk.qcow2"))
	key, err := os.ReadFile(v.file("key.pub"))
	if err != nil {
		t.Fatal(err)
	}
	os.Mkdir(v.file("cidata"), 0o755)
	for name, text := range map[string]string{
		"meta-data": "instance-id: test\nlocal-hostname: server\n",
		"user-data": "#cloud-config\nssh_authorized_keys:\n  - " + string(key),
	} {
		if err := os.WriteFile(v.file("cidata/"+name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for guest := range v.ports {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close() // after the loop, so that all are different
		v.ports[guest] = l.Addr().(*net.TCPAddr).Port
	}
	t.Cleanup(v.stop)
	t.Cleanup(v.explain)
	return v
}

// Disk puts one more disk in a machine that is off.
func (v *VM) Disk(d disk) {
	v.t.Helper()
	v.tool("qemu-img", "create", "-q", "-f", "raw", v.file(d.serial+".img"), fmt.Sprint(d.size))
	v.disks = append(v.disks, d)
}

// Start turns the machine on.
func (v *VM) Start() {
	v.t.Helper()
	program, machine, firmware := "qemu-system-x86_64", "q35", ""
	if v.arch == "arm64" {
		program, machine, firmware = "qemu-system-aarch64", "virt", "edk2-aarch64-code.fd"
	}
	speed, processor := "tcg", "max" // another kind of processor: possible, but slow
	if v.arch == runtime.GOARCH {
		speed, processor = map[string]string{"darwin": "hvf", "linux": "kvm"}[runtime.GOOS], "host"
	}
	forwards := ""
	for guest, host := range v.ports {
		forwards += fmt.Sprintf(",hostfwd=tcp:127.0.0.1:%d-:%d", host, guest)
	}
	boot := "virtio-blk-pci,drive=system,bootindex=0"
	if v.bootSerial != "" {
		boot += ",serial=" + v.bootSerial
	}
	args := []string{
		program, "-machine", machine, "-accel", speed, "-cpu", processor, "-smp", "2", "-m", "2G",
		"-display", "none", "-serial", "file:" + v.file("console.log"),
		"-qmp", "unix:" + v.file("qmp.sock") + ",server=on,wait=off",
		// The firmware of a PC tries an empty SATA disk first, and stops there.
		"-drive", "if=none,id=system,format=qcow2,file=" + v.file("disk.qcow2"),
		"-device", boot,
		"-drive", "if=virtio,format=raw,readonly=on,file.driver=vvfat,file.label=cidata,file.dir=" + v.file("cidata"),
		"-device", "ich9-ahci,id=sata",
		"-netdev", "user,id=cable,restrict=on" + forwards, "-device", "virtio-net-pci,netdev=cable,romfile=",
	}
	format := "raw"
	if v.overlays {
		format = "qcow2"
	}
	for i, d := range v.disks {
		device := map[string]string{"sata": fmt.Sprintf("ide-hd,rotation_rate=7200,bus=sata.%d", i), "nvme": "nvme"}[d.kind]
		args = append(args, "-drive", "if=none,format="+format+",id="+d.serial+",file="+v.file(d.serial+".img"),
			"-device", device+",id=disk-"+d.serial+",drive="+d.serial+",serial="+d.serial)
	}
	if firmware != "" {
		args = append(args, "-bios", firmware)
	}
	// The machine goes off when our end of the pipe closes, also when the test crashes.
	c := exec.Command("sh", append([]string{"-c", `"$@" & cat; kill -9 $!`, "sh"}, args...)...)
	c.Stderr = &bytes.Buffer{}
	power, err := c.StdinPipe()
	if err == nil {
		err = c.Start()
	}
	if err != nil {
		v.t.Fatal(err)
	}
	v.power, v.off = power, make(chan error, 1)
	go func() { v.off <- c.Wait() }()

	limit := 2 * time.Minute
	if speed == "tcg" {
		limit *= 5
	}
	for end := time.Now().Add(limit); ; time.Sleep(300 * time.Millisecond) {
		if _, err = v.Run("cloud-init status --wait >/dev/null || [ $? = 2 ]"); err == nil {
			return
		}
		if time.Now().After(end) {
			v.t.Fatalf("the machine does not start: %v\n%s", err, c.Stderr)
		}
	}
}

// PowerCut turns the machine off at once, as when the power fails.
func (v *VM) PowerCut() {
	v.t.Helper()
	if v.power == nil {
		return
	}
	v.power.Close()
	<-v.off
	v.power = nil
}

func (v *VM) stop() { v.PowerCut() }

// Cable takes the network cable out, or puts it in.
func (v *VM) Cable(in bool) {
	v.t.Helper()
	v.order("set_link", map[string]any{"name": "cable", "up": in})
}

// Hang makes a disk so slow that it does not end a write, as a disk that dies. With
// false it is a good disk again.
func (v *VM) Hang(serial string, on bool) {
	v.t.Helper()
	limits := map[string]any{"id": "disk-" + serial, "bps": 0, "bps_rd": 0, "bps_wr": 0, "iops": 0, "iops_rd": 0, "iops_wr": 0}
	if on {
		limits["bps_wr"] = 1
	}
	v.order("block_set_io_throttle", limits)
}

// order gives an order to QEMU, which is the hardware of the machine.
func (v *VM) order(name string, arguments map[string]any) {
	v.t.Helper()
	c, err := net.Dial("unix", v.file("qmp.sock"))
	if err != nil {
		v.t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	out, answers := json.NewEncoder(c), json.NewDecoder(c)
	type m = map[string]any
	for _, order := range []m{{"execute": "qmp_capabilities"}, {"execute": name, "arguments": arguments}} {
		out.Encode(order)
		for {
			var a m
			if err := answers.Decode(&a); err != nil || a["error"] != nil {
				v.t.Fatal(name, a["error"], err)
			}
			if a["return"] != nil {
				break
			}
		}
	}
}

// Run runs a command in the machine, as a person with the right to use sudo.
func (v *VM) Run(command string) (string, error) {
	c := v.ssh(command)
	out, err := c.CombinedOutput()
	return strings.ReplaceAll(string(out), "\r\n", "\n"), err // apt writes as for a terminal
}

// Copy puts a file of this computer in the machine.
func (v *VM) Copy(local, remote string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	c := v.ssh("cat >'" + remote + "'")
	c.Stdin = f
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// Program builds one of our own small programs and puts it in the machine.
func (v *VM) Program(folder, remote string) {
	v.t.Helper()
	local := v.file(filepath.Base(remote))
	c := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w", "-o", local, folder)
	c.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+v.arch)
	if out, err := c.CombinedOutput(); err != nil {
		v.t.Fatalf("%s: %v\n%s", folder, err, out)
	}
	if err := v.Copy(local, remote); err != nil {
		v.t.Fatal(err)
	}
	v.must("chmod +x " + remote)
}

func (v *VM) ssh(command string) *exec.Cmd {
	return exec.Command("ssh", "-F", "/dev/null", "-i", v.file("key"), "-p", fmt.Sprint(v.ports[22]),
		"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"debian@127.0.0.1", command)
}

// Packages gives packages of Debian to apt in the machine, as Debian itself does it
// on a server with internet.
func (v *VM) Packages(names ...string) {
	v.t.Helper()
	folder, list, _ := strings.Cut(packages, "\n")
	v.must("sudo rm -f /etc/apt/sources.list /etc/apt/sources.list.d/* && sudo install -d -o debian /srv/debian")
	for _, name := range names {
		found := false
		for line := range strings.Lines(list) {
			f := strings.Fields(line)
			if len(f) != 2 || !strings.HasPrefix(filepath.Base(f[1]), name+"_") || !strings.HasSuffix(f[1], "_"+v.arch+".deb") && !strings.HasSuffix(f[1], "_all.deb") {
				continue
			}
			path, err := fetch(folder+f[1], f[0])
			if err == nil {
				err = v.Copy(path, "/srv/debian/"+filepath.Base(path))
			}
			if err != nil {
				v.t.Fatal(err)
			}
			found = true
		}
		if !found {
			v.t.Fatalf("packages.txt has no %s for %s", name, v.arch)
		}
	}
	v.must(`cd /srv/debian && for f in *.deb; do dpkg-deb -f $f && echo "Filename: ./$f" && echo "Size: $(stat -c %s $f)" && echo "SHA256: $(sha256sum $f | cut -d' ' -f1)" && echo; done >Packages &&
		echo 'deb [trusted=yes] file:/srv/debian ./' | sudo tee /etc/apt/sources.list && sudo apt-get update`)
}

// Port is the port on this computer that leads to a port of the machine.
func (v *VM) Port(guest int) int { return v.ports[guest] }

func (v *VM) file(name string) string { return filepath.Join(v.dir, name) }

func (v *VM) tool(name string, args ...string) {
	v.t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		v.t.Fatalf("%s: %v\n%s", name, err, out)
	}
}

// explain shows what the machine says when a test fails.
func (v *VM) explain() {
	if !v.t.Failed() || v.power == nil {
		return
	}
	if out, err := v.Run("sudo journalctl --no-pager -o short-precise -n 60 -u 'knurlos*'"); err == nil {
		v.t.Log("log of the services:\n" + out)
		return
	}
	console, _ := os.ReadFile(v.file("console.log"))
	v.t.Logf("console:\n%s", console[max(0, len(console)-4000):])
}

var download sync.Mutex

// image gives the path of the Debian image.
func image(arch string) (string, error) {
	folder, list, _ := strings.Cut(images, "\n")
	var sum, name string
	for line := range strings.Lines(list) {
		if f := strings.Fields(line); len(f) == 2 && strings.Contains(f[1], "-"+arch+"-") {
			sum, name = f[0], f[1]
		}
	}
	if name == "" {
		return "", fmt.Errorf("image.txt has none for %s", arch)
	}
	return fetch(folder+name, sum)
}

// fetch gives the path of a file from Debian, which comes from there one time.
func fetch(address, sum string) (string, error) {
	download.Lock()
	defer download.Unlock()
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(home, ".cache", "knurlos", filepath.Base(address))
	if check(path, sum) == nil {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	a, err := http.Get(address)
	if err != nil {
		return "", err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", address, a.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(path), "new-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, a.Body)
	if err2 := f.Close(); err == nil {
		err = err2
	}
	if err == nil {
		err = check(f.Name(), sum)
	}
	if err != nil {
		return "", err
	}
	return path, os.Rename(f.Name(), path)
}

func check(path, sum string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := map[int]func() hash.Hash{64: sha256.New, 128: sha512.New}[len(sum)]()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("the checksum is %s and not %s", got, sum)
	}
	return nil
}
