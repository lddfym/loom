package server

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Check direct imports in production files. The composition root may know
// concrete implementations. Tests may assemble real adapters and policies.
func TestComponentDependencies(t *testing.T) {
	const root = "loom/internal/server/"
	rules := map[string][]string{
		"collaboration/":              {root + "policies/", root + "transport/", root + "store", root + "runtimemanager", "github.com/modelcontextprotocol/"},
		"collaboration/messaging/":    {"loom/internal/"},
		"collaboration/member/human/": {root + "collaboration/member/ai"},
		"collaboration/member/ai/":    {root + "collaboration/member/human"},
		"transport/":                  {root + "policies/"},
		"policies/":                   {root + "transport/", root + "store", root + "runtimemanager", "github.com/modelcontextprotocol/"},
	}
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative := strings.TrimPrefix(filepath.ToSlash(path), "../")
		service, local, _ := strings.Cut(relative, "/")
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			name, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if dep, ok := strings.CutPrefix(name, "loom/internal/"); ok {
				target, _, _ := strings.Cut(dep, "/")
				if target != "api" && service != target {
					t.Errorf("%s imports service %s", path, name)
				}
			}
			if service != "server" {
				continue
			}
			if strings.HasPrefix(local, "policies/") && (name == root+"collaboration" || name == "loom/internal/server") {
				t.Errorf("%s imports composition root %s", path, name)
			}
			for dir, banned := range rules {
				if !strings.HasPrefix(local, dir) {
					continue
				}
				for _, prefix := range banned {
					if strings.HasPrefix(name, prefix) {
						t.Errorf("%s imports %s across the %s boundary", path, name, dir)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
