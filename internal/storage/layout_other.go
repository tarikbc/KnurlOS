//go:build !linux

package storage

import "context"

func createPlatform(context.Context, Plan, []byte, []byte, Layout) error { return errUnsupported }
