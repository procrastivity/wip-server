package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// OverlapAdapter is an opt-in, disposable-runtime-only observation seam.
// It holds the actual handler after SQL succeeds inside its transaction.
// Blocking observes the backend's real serialization boundary, not elapsed time.
type OverlapAdapter interface {
	ArmOverlap(*Target, string, string) (*Overlap, error)
}

type Overlap struct {
	Directory, Writer string
	Blocking          func(context.Context, []string) (any, error)
}

func (o *Overlap) WaitHeld(ctx context.Context) error {
	return PollOverlap(ctx, func() (bool, error) {
		_, err := os.Stat(filepath.Join(o.Directory, o.Writer+".held"))
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	})
}

func (o *Overlap) WaitBlocked(ctx context.Context, peers []string) (any, error) {
	// Every peer must have entered the real backend, not merely the HTTP client.
	for _, id := range peers {
		if err := PollOverlap(ctx, func() (bool, error) {
			_, err := os.Stat(filepath.Join(o.Directory, id+".entered"))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		}); err != nil {
			return nil, fmt.Errorf("request %s never entered backend: %w", id, err)
		}
	}
	return o.Blocking(ctx, peers)
}

func (o *Overlap) Release() error {
	return os.WriteFile(filepath.Join(o.Directory, o.Writer+".release"), nil, 0600)
}

// PollOverlap uses time only as a deadline/poll cadence. Success always
// requires a positive backend observation; a quiet interval cannot pass.
func PollOverlap(ctx context.Context, observe func() (bool, error)) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := observe()
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
