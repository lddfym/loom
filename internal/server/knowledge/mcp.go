package knowledge

import (
	"fmt"
	"regexp"
	"strings"
)

// Services stores public MCP descriptions. Only the execution machine
// knows the commands, endpoints and available operations.
type Services map[string]string

var serviceName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var operationName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (s Services) Validate() error {
	for key := range s {
		if !serviceName.MatchString(key) || strings.Contains(key, "__") || strings.HasSuffix(key, "_") {
			return fmt.Errorf("无效 MCP 服务名 %q，请使用英文字母、数字、单下划线或连字符", key)
		}
	}
	return nil
}
func (s Services) HasToolReference(ref string) bool {
	name, operation, _ := strings.Cut(ref, ".")
	_, ok := s[name]
	return ok && operationName.MatchString(operation)
}
