//go:build !linux

package panel

import "context"

// Other hosts only run the browser tests.
func watchSources(context.Context, chan<- string) {}
