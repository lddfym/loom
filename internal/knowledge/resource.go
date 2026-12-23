package knowledge

import (
	"errors"
	"fmt"
	"strings"
)

// Resources describes reusable material, independent of session state.
type Resources struct {
	Rules     map[string]string   `json:"rules,omitempty"`
	Knowledge Index               `json:"knowledge"`
	Models    map[string][]string `json:"models"`
	Skills    Skills              `json:"skills"`
	Services  Services            `json:"services"`
}

func NewResources() Resources {
	return Resources{Rules: map[string]string{}, Knowledge: Index{}, Models: map[string][]string{}, Skills: Skills{}, Services: Services{}}
}

func (r Resources) Validate() error {
	if r.Skills == nil || r.Services == nil || r.Models == nil {
		return errors.New("资源表不完整")
	}
	if err := r.Knowledge.Validate(); err != nil {
		return err
	}
	if err := r.Skills.Validate(); err != nil {
		return err
	}
	if err := r.Services.Validate(); err != nil {
		return err
	}
	for k, value := range r.Rules {
		if strings.TrimSpace(k) == "" || len(k) > 256 || strings.TrimSpace(value) == "" || len(value) > 2048 {
			return fmt.Errorf("规则 %q 需要简洁的来源和值", k)
		}
	}
	for k := range r.Models {
		if strings.TrimSpace(k) == "" || strings.HasPrefix(k, "-") {
			return fmt.Errorf("无效模型 %q", k)
		}
	}
	return nil
}

// Check resolves references without granting any new permissions.
func (r Resources) Check(entries, skills, tools []string) error {
	for _, key := range entries {
		if _, ok := r.Knowledge[key]; !ok {
			return fmt.Errorf("找不到知识 %q", key)
		}
	}
	for _, key := range skills {
		if r.Skills[key] == "" {
			return fmt.Errorf("缺少技能 %q", key)
		}
	}
	for _, key := range tools {
		if !r.Services.HasToolReference(key) {
			return fmt.Errorf("缺少工具 %q，请使用 服务名.工具名", key)
		}
	}
	return nil
}
