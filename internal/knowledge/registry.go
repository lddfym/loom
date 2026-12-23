package knowledge

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed builtin/*.md
var builtin embed.FS

// Workflows resolves workflow names for a given project directory.
type Workflows struct {
	globalDir string
}

func NewWorkflows(globalDir string) *Workflows {
	return &Workflows{globalDir: globalDir}
}

// List merges workflows by name. Project files override global files, and
// both override the embedded defaults. A malformed file only affects itself.
func (r *Workflows) List(projectCwd string) ([]Workflow, []error) {
	set := map[string]Workflow{}
	var issues []error
	load := func(files fs.FS, base, source string) {
		entries, err := fs.ReadDir(files, ".")
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				issues = append(issues, fmt.Errorf("%s workflows: %w", source, err))
			}
			return
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			path := filepath.Join(base, entry.Name())
			body, err := fs.ReadFile(files, entry.Name())
			if err != nil {
				issues = append(issues, fmt.Errorf("%s: %w", path, err))
				continue
			}
			w, err := ParseWorkflow(path, body, source)
			if err != nil {
				issues = append(issues, err)
				continue
			}
			set[w.Name] = w
		}
	}

	defaults, err := fs.Sub(builtin, "builtin")
	if err != nil {
		issues = append(issues, err)
	} else {
		load(defaults, "", "builtin")
	}
	if r.globalDir != "" {
		load(os.DirFS(r.globalDir), r.globalDir, "global")
	}
	if projectCwd != "" {
		dir := filepath.Join(projectCwd, ".loom", "workflows")
		load(os.DirFS(dir), dir, "project")
	}

	out := make([]Workflow, 0, len(set))
	for _, w := range set {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, issues
}

// Get resolves one workflow by name.
func (r *Workflows) Get(name, projectCwd string) (Workflow, bool) {
	if name == "none" {
		return Workflow{Name: "none"}, true
	}
	if name == "" {
		name = "default"
	}
	wfs, _ := r.List(projectCwd)
	for _, w := range wfs {
		if w.Name == name {
			return w, true
		}
	}
	return Workflow{}, false
}

// Publish manages only canonical global Markdown files. Project overrides and
// built-in workflows are never overwritten by task reviews.
func (r *Workflows) Publish(name, body string, replace bool) error {
	if !validName(name) || name == "none" || r.globalDir == "" {
		return fmt.Errorf("工作流名须为英文、数字、短横线或下划线")
	}
	path := filepath.Join(r.globalDir, name+".md")
	prev, exists := r.Get(name, "")
	if exists != replace || exists && (prev.Source != "global" || prev.Path != path) {
		return fmt.Errorf("请核对工作流名称，仅支持更新同名的全局文件")
	}
	data := []byte(strings.TrimSpace(body) + "\n")
	wf, err := ParseWorkflow(path, data, "global")
	if err != nil {
		return err
	}
	if wf.Name != name {
		return fmt.Errorf("工作流标题与文件名不匹配")
	}
	if err := os.MkdirAll(r.globalDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(r.globalDir, ".publish-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	if !replace {
		return os.Link(f.Name(), path)
	}
	return os.Rename(f.Name(), path)
}
