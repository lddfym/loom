package prepare

import (
	"context"
	"errors"
	"os"
	"strings"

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
	// Each ID is downloaded once, but every occurrence retains its position.
	paths := make(map[string]string)
	var prompt strings.Builder
	for _, block := range t.InputContent() {
		if block.Type == "text" {
			prompt.WriteString(block.Text)
			continue
		}
		id := block.Artifact
		path, ok := paths[id]
		if !ok {
			grant := t.ReadGrants[id]
			if grant == "" {
				cleanup()
				return nil, errors.New("missing artifact read grant")
			}
			path, err = c.Download(ctx, id, dir, grant)
			if err != nil {
				cleanup()
				return nil, err
			}
			paths[id] = path
		}
		prompt.WriteString("\nAttachment: " + path + "\n")
	}
	t.Prompt = prompt.String()
	t.Content = nil
	t.ReadGrants = nil
	return cleanup, nil
}
