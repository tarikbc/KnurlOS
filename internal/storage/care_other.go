//go:build !linux

package storage

import (
	"context"
	"github.com/tarikbc/KnurlOS/internal/look"
)

func CareFacts([]look.Storage) {}

func RunCare(context.Context) error                { return errUnsupported }
func Check(context.Context, Plan) (Receipt, error) { return Receipt{}, errUnsupported }
