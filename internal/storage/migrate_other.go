//go:build !linux

package storage

import (
	"context"
	"os"
)

// Non-Linux tests exercise only portable manifest fields on fixtures.
func migrationAttributes(*os.Root, string) (string, error) { return "", nil }
func SaveSettings(context.Context, Plan) error             { return errUnsupported }
func InspectSettings(context.Context, Plan) (RestoreReview, error) {
	return RestoreReview{}, errUnsupported
}
func Migrate(context.Context, Plan) (Receipt, error) { return Receipt{}, errUnsupported }
