package storage

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The worker accepts a plan only on an inherited private Unix socket. The
// parent keeps the operation lock and acknowledges the first possible write
// only after the journal reaches stable storage. Never serialize the key.
type volumeRequest struct {
	ID      string
	Actor   int64
	Intent  Intent
	Expires time.Time
	Length  int
}
type volumeReply struct {
	Manifest migrationManifest
	Write    bool
	Result   PreviewResult
	Problem  string
}

func volumeWorker(ctx context.Context, p Plan, secret []byte) (PreviewResult, error) {
	var empty PreviewResult
	if len(secret) > 4096 || !jobID.MatchString(p.ID) || p.Actor < 1 || !time.Now().Before(p.Expires) {
		return empty, errBad
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return empty, errVolume
	}
	parent := os.NewFile(uintptr(pair[0]), "controller")
	child := os.NewFile(uintptr(pair[1]), "volume")
	defer parent.Close()
	defer child.Close()
	limit := 105 * time.Second
	if p.Intent.Action == "migrate" {
		limit = 7 * 24 * time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "volume-worker")
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.ExtraFiles = []*os.File{child}
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWNS, Pdeathsig: unix.SIGTERM}
	cmd.Cancel = func() error { return cmd.Process.Signal(unix.SIGTERM) }
	cmd.WaitDelay = 12 * time.Second
	if cmd.Start() != nil {
		return empty, errVolume
	}
	child.Close()
	return readVolume(ctx, cmd, parent, p, secret)
}

func readVolume(ctx context.Context, cmd *exec.Cmd, pipe *os.File, p Plan, secret []byte) (PreviewResult, error) {
	defer cmd.Wait()
	defer pipe.Close()
	var reply volumeReply
	request := volumeRequest{p.ID, p.Actor, p.Intent, p.Expires, len(secret)}
	header, err := json.Marshal(request)
	if err != nil || len(header) > 65535 || binary.Write(pipe, binary.BigEndian, uint16(len(header))) != nil {
		return reply.Result, errVolume
	}
	if _, err := pipe.Write(header); err != nil {
		return reply.Result, errVolume
	}
	if _, err := pipe.Write(secret); err != nil {
		return reply.Result, errVolume
	}
	decode := json.NewDecoder(io.LimitReader(pipe, 1<<20))
	if decode.Decode(&reply) != nil {
		return reply.Result, errVolume
	}
	if reply.Write && p.Intent.Action == "migrate" {
		return PreviewResult{}, startMigration(ctx, p, pipe, decode, reply.Manifest)
	}
	if reply.Write {
		if p.Intent.Action != "keep" {
			return PreviewResult{}, errBad
		}
		if err := beforeWrite(ctx, "keep", 1, 35); err != nil {
			return PreviewResult{}, err
		}
		if _, err := pipe.Write([]byte{1}); err != nil {
			return PreviewResult{}, errVolume
		}
		reply = volumeReply{}
		if decode.Decode(&reply) != nil || reply.Write {
			return PreviewResult{}, errVolume
		}
	}
	if reply.Problem != "" {
		return PreviewResult{}, errors.New(reply.Problem)
	}
	if p.Intent.Action == "keep" && reply.Result.Format == "" {
		return PreviewResult{}, errVolume
	}
	return reply.Result, nil
}

func workerPeer() bool {
	parent := os.Getppid()
	peer, err := unix.GetsockoptUcred(3, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || os.Geteuid() != 0 || peer.Uid != 0 || int(peer.Pid) != parent || parent <= 1 {
		return false
	}
	same := func(path string, want bool) bool {
		a, ea := os.Stat("/proc/self/" + path)
		b, eb := os.Stat(fmt.Sprintf("/proc/%d/%s", parent, path))
		return ea == nil && eb == nil && os.SameFile(a, b) == want
	}
	return same("exe", true) && same("ns/mnt", false)
}

func RunVolumeWorker() int {
	if !workerPeer() || unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, "") != nil {
		return 1
	}
	pipe := os.NewFile(3, "volume")
	defer pipe.Close()
	unix.CloseOnExec(3)
	ctx, stop := signal.NotifyContext(context.Background(), unix.SIGTERM)
	defer stop()

	var request volumeRequest
	// Read exactly the header. A buffered JSON decoder would also retain
	// a second, uncleared copy of any key bytes sent with the header.
	var size uint16
	if binary.Read(pipe, binary.BigEndian, &size) != nil {
		return 1
	}
	header := make([]byte, size)
	if _, err := io.ReadFull(pipe, header); err != nil || json.Unmarshal(header, &request) != nil || request.Length < 0 || request.Length > 4096 || !jobID.MatchString(request.ID) || request.Actor < 1 || !time.Now().Before(request.Expires) {
		return 1
	}
	secret := make([]byte, request.Length)
	defer clear(secret)
	if _, err := io.ReadFull(pipe, secret); err != nil {
		return 1
	}
	encoder := json.NewEncoder(pipe)
	if request.Intent.Action == "migrate" {
		bound, cancel := context.WithTimeout(ctx, 7*24*time.Hour)
		defer cancel()
		manifest, err := migrateVolume(bound, Plan{ID: request.ID, Intent: request.Intent}, pipe)
		if encoder.Encode(volumeReply{Manifest: manifest, Problem: publicProblem(err)}) != nil {
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	approve := func() error {
		if ctx.Err() != nil || !time.Now().Before(request.Expires) || encoder.Encode(volumeReply{Write: true}) != nil {
			return errJournal
		}
		var ack [1]byte
		if _, err := io.ReadFull(pipe, ack[:]); err != nil || ack[0] != 1 {
			return errJournal
		}
		return nil
	}
	result, err := inspectVolume(ctx, request, secret, approve)
	if encoder.Encode(volumeReply{Result: result, Problem: publicProblem(err)}) != nil {
		return 1
	}
	return 0
}
