package storage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"

	api "loom/internal/api/storage"
)

// ServePublisher is the stdio mode of loom-storage. Run from the Agent
// workspace with an upload-only capability, never the Storage signing key.
func ServePublisher(in io.Reader, out io.Writer, base, grant string) error {
	if base == "" || grant == "" {
		return errors.New("missing storage URL or upload grant")
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		var q struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name      string
				Arguments struct{ Path string }
			}
		}
		if json.Unmarshal(scanner.Bytes(), &q) != nil || len(q.ID) == 0 {
			continue
		}
		response := map[string]any{"jsonrpc": "2.0", "id": q.ID}
		switch q.Method {
		case "initialize":
			response["result"] = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": struct{}{}}, "serverInfo": map[string]string{"name": "loom-storage", "version": "1"}}
		case "ping":
			response["result"] = struct{}{}
		case "tools/list":
			response["result"] = map[string]any{"tools": []any{map[string]any{"name": "publish_file", "description": "Publish a regular file relative to the workspace", "inputSchema": map[string]any{"type": "object", "required": []string{"path"}, "properties": map[string]any{"path": map[string]string{"type": "string"}}}}}}
		case "tools/call":
			if q.Params.Name != "publish_file" {
				response["error"] = map[string]any{"code": -32602, "message": "unknown tool"}
				break
			}
			id, err := publish(root, q.Params.Arguments.Path, base, grant)
			text := "file publication failed"
			v := map[string]any{"isError": err != nil}
			if err == nil {
				obj := map[string]string{"artifact_id": id}
				v["structuredContent"] = obj
				b, _ := json.Marshal(obj)
				text = string(b)
			}
			v["content"] = []any{map[string]string{"type": "text", "text": text}}
			response["result"] = v
		default:
			response["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		if err := json.NewEncoder(out).Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func publish(root *os.Root, path, base, grant string) (string, error) {
	if !filepath.IsLocal(path) {
		return "", errors.New("invalid path")
	}
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("expected a regular file")
	}
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	rd, wr := io.Pipe()
	defer rd.Close()
	form := multipart.NewWriter(wr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/v1/artifacts", rd)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+grant)
	go func() {
		p, err := form.CreateFormFile("file", filepath.Base(path))
		if err == nil {
			_, err = io.Copy(p, file)
		}
		if err == nil {
			err = form.Close()
		}
		wr.CloseWithError(err)
	}()
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var a api.Artifact
	if resp.StatusCode != 201 || json.NewDecoder(resp.Body).Decode(&a) != nil || a.State != "ready" || a.ID == "" {
		return "", errors.New("publication rejected")
	}
	return a.ID, nil
}
