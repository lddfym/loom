package collaboration

import (
	"encoding/json"
	"errors"

	"slices"
	"strings"

	"loom/internal/api/resource"
	"loom/internal/server/collaboration/member/ai/execution"
)

// Only offer temporary capability choices supported by this harness.
func choices(a Agent, h resource.Harness) Options {
	o := Options{Skills: a.Optional.Skills}
	for _, v := range a.Optional.Tools {
		if slices.Contains(h.Tools, v) {
			o.Tools = append(o.Tools, v)
		}
	}
	for _, v := range a.Optional.Models {
		if v == h.DefaultModel || slices.Contains(h.Models, v) {
			o.Models = append(o.Models, v)
		}
	}
	return o
}

// The budget is charged only when this attempt is committed.
func validateSelection(s *Session, o Options, want *execution.Selection) error {
	if !subset(o.Skills, want.Skills) || !subset(o.Tools, want.Tools) ||
		want.Model != "" && !slices.Contains(o.Models, want.Model) {
		return errors.New("所选能力未授权或执行机不可用")
	}
	if s.Closed() || s.Used >= s.Budget {
		return errors.New("会话未开放自主调用或已用完预算")
	}
	return nil
}

func parseSelection(text string) (*execution.Selection, error) {
	var want execution.Selection
	if err := json.Unmarshal([]byte(text), &want); err != nil || strings.TrimSpace(want.Task) == "" {
		return nil, errors.New("无效的 @use 请求")
	}
	want.Tools = cleanTags(want.Tools)
	want.Skills = cleanTags(want.Skills)
	if len(want.Skills)+len(want.Tools) == 0 && want.Model == "" {
		return nil, errors.New("未指定能力")
	}
	return &want, nil
}
