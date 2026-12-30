package knowledge

import (
	"fmt"
	"regexp"
	"strings"
)

type Skills map[string]string

var skillName = regexp.MustCompile(`^[\pL\pN_-]+$`)

func (s Skills) Validate() error {
	for key, body := range s {
		if len(key) > 64 || !skillName.MatchString(key) || strings.TrimSpace(body) == "" {
			return fmt.Errorf("无效技能 %q", key)
		}
	}
	return nil
}

// Instructions preserves the selection order. Callers validate grants first.
func (s Skills) Instructions(keys []string) string {
	var b strings.Builder
	for _, key := range keys {
		if body, ok := s[key]; ok {
			fmt.Fprintf(&b, "\n## Skill %s\n%s", key, body)
		}
	}
	return b.String()
}
