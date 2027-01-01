//go:build !linux

package storage

import (
	"context"
	"os"
)

func volumeWorker(context.Context, Plan, []byte) (PreviewResult, error) {
	return PreviewResult{}, errUnsupported
}
func RunVolumeWorker() int                               { return 1 }
func Pin(Disk) (*os.File, error)                         { return nil, errUnsupported }
func PinManaged(context.Context, Disk) (*os.File, error) { return nil, errUnsupported }
