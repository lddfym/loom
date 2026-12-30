package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
)

// Workflow is a Markdown instruction set, never code.
type Workflow struct {
	Name        string
	Description string
	WhenToUse   string
	Version     string
	Body        string
	Markdown    string
	Source      string // builtin | global
	Path        string
	Hash        string
}

// Parse reads frontmatter + body. Frontmatter is a deliberately small YAML
// subset: `key: value` lines. Anything else is ignored, not guessed at.
func ParseWorkflow(path string, b []byte, source string) (Workflow, error) {
	text := strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r\n", "\n")
	w := Workflow{
		Name:     strings.TrimSuffix(filepath.Base(path), ".md"),
		Source:   source,
		Markdown: text,
		Path:     path,
	}
	body := text
	if strings.HasPrefix(text, "---\n") {
		rest := text[4:]
		if idx := strings.Index(rest, "\n---"); idx >= 0 {
			meta := rest[:idx]
			tail := rest[idx+4:]
			body = strings.TrimPrefix(tail, "\n")
			for _, line := range strings.Split(meta, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k = strings.ToLower(strings.TrimSpace(k))
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				switch k {
				case "name":
					if v != "" {
						w.Name = v
					}
				case "description":
					w.Description = v
				case "when_to_use":
					w.WhenToUse = v
				case "version":
					w.Version = v
				}
			}
		}
	}
	if !validName(w.Name) {
		return Workflow{}, fmt.Errorf("%s: invalid workflow name %q", path, w.Name)
	}
	if w.Version == "" {
		w.Version = "1"
	}
	w.Body = strings.TrimSpace(body)
	if w.Body == "" {
		return Workflow{}, fmt.Errorf("%s: empty workflow body", path)
	}
	h := sha256.Sum256([]byte(w.Name + "|" + w.Version + "|" + w.Body))
	w.Hash = hex.EncodeToString(h[:])[:12]
	return w, nil
}

func validName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
