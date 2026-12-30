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
