package unlock

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

type actorKey struct{}

func WithOwner(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, actorKey{}, id)
}
func Owner(ctx context.Context) int64 { id, _ := ctx.Value(actorKey{}).(int64); return id }

type activity struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Actor  int64     `json:"actor"`
	Member int       `json:"member"`
	Result string    `json:"result"`
}

// The operation lock covers this bounded history. Keep only identifiers,
// times and fixed result names. Do not copy the input or any command output.
func (e *engine) record(op Progress, actor int64) error {
	dir := e.history
	if dir == "" {
		dir = e.dir
	}
	path := filepath.Join(dir, "activity.json")
	var all []activity
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &all) != nil {
			return ErrConfig
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	result := op.Problem
	if result == "" {
		result = op.State
	}
	row := activity{op.ID, time.Now().UTC(), actor, op.Member, result}
	if n := len(all); n > 0 {
		if all[n-1].ID == op.ID {
			all = all[:n-1]
		} else if all[n-1].Result == "opening" || all[n-1].Result == "mounting" {
			all[n-1].Result = "interrupted"
		}
	}
	all = append(all, row)
	data, err = json.Marshal(all[max(0, len(all)-256):])
	if err != nil {
		return err
	}
	return file.Save(path, data)
}
