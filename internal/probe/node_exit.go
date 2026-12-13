package probe

import (
	"context"
	"time"

	"rain/internal/model"
)

// NodeExit starts one temporary node session. Cancellation closes the request,
// joins its core and removes its configuration before returning.
func NodeExit(ctx context.Context, node model.Node, settings model.Settings, dir string) (Exit, error) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	var result Exit
	err := isolatedProxy(ctx, node, settings, dir, func(port int) error {
		var err error
		result, err = CheckExit(ctx, port)
		return err
	})
	return result, err
}
