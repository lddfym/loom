package prepare

import (
	"context"
	"errors"
	"os"

	"loom/internal/api/execution"
	"loom/internal/runtime/storageclient"
)

func Input(ctx context.Context, root string, t *protocol.ExecutionRequest) error {
	dir, err := Workspace(root, t.Cwd)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	t.Cwd = dir
	if t.InitWorkspace {
		_, err = Scaffold(dir)
	}
	return err
}

func Files(ctx context.Context, t *protocol.ExecutionRequest, c *storageclient.Client) (func(), error) {
	if c == nil {
		return nil, errors.New("artifact storage not configured")
	}
	dir, err := os.MkdirTemp(t.Cwd, ".loom-input-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	for _, id := range t.Artifacts {
		path, err := c.Download(ctx, id, dir, t.ReadGrants[id])
		if err != nil {
			cleanup()
			return nil, err
		}
		t.Prompt += "\nAttachment: " + path
	}
	t.ReadGrants = nil
	return cleanup, nil
}
