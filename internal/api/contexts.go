package api

import (
	"context"
	"time"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/client"
)

// Since tsbox 0.9, tsboxd builds a box from the snapshot of its scripts' directories that a client uploaded
// (build contexts), not from the files themselves. Files edited here therefore reach a box only after they are
// uploaded again (client.RefreshContexts, like the tsbox CLI before start and update): updateBox does that, and
// startFresh and restartFresh swap the new snapshot in before the box starts. Against a tsboxd without build
// contexts (before 0.9) nothing changes.

// freshSpec returns the specification of a box with refreshed contexts and whether one changed.
func freshSpec(ctx context.Context, c *client.Client, name string) (tsbox.BoxSpec, bool, error) {
	info, err := c.Inspect(ctx, name)
	if err != nil {
		return tsbox.BoxSpec{}, false, err
	}
	spec := info.Spec
	changed, err := c.RefreshContexts(ctx, &spec)
	return spec, changed, err
}

// startFresh starts a box with the current content of its files.
func startFresh(ctx context.Context, c *client.Client, name string) (client.Box, error) {
	spec, changed, err := freshSpec(ctx, c, name)
	if err != nil {
		return client.Box{}, err
	}
	if changed {
		// Env stays empty: tsboxd keeps the env: secrets the box already has.
		if _, err := c.Update(ctx, name, client.UpdateRequest{Spec: spec}); err != nil {
			return client.Box{}, err
		}
	}
	return c.Start(ctx, name, nil)
}

// restartFresh restarts a box with the current content of its files. With changed files the update itself
// replaces the running box; a stopped box is started afterwards.
func restartFresh(ctx context.Context, c *client.Client, name string, grace time.Duration) (client.Box, error) {
	spec, changed, err := freshSpec(ctx, c, name)
	if err != nil {
		return client.Box{}, err
	}
	if !changed {
		return c.Restart(ctx, name, grace)
	}
	req := client.UpdateRequest{Spec: spec}
	if grace > 0 {
		req.Grace = grace.String()
	}
	b, err := c.Update(ctx, name, req)
	if err != nil || b.State == tsbox.BoxRunning || b.State == tsbox.BoxStarting {
		return b, err
	}
	return c.Start(ctx, name, nil)
}
