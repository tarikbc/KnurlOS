//go:build !linux

package storage

import "context"

func createPlatform(context.Context, Plan, []byte, []byte, Layout) error { return errUnsupported }

func inspectUnwritten(ctx context.Context, r Receipt, inv Inventory) (Receipt, error) {
	return r, errUnsupported
}
