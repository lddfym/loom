package collaboration

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"loom/internal/runtime"
)

// Options are grants to request a temporary capability, not active grants.
type Options struct {
	Skills []string `json:"skills,omitempty"`
	Tools  []string `json:"tools,omitempty"`
	Models []string `json:"models,omitempty"`
}
type selection struct {
	Skills []string `json:"skills"`
	Tools  []string `json:"tools"`
	Model  string   `json:"model"`
	Task   string   `json:"task"`
}

func choices(a Agent, h runtime.Harness) Options {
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

func offer(s *Session, o Options) string {
	if s.Task == nil || s.Task.Closed() || s.Task.Budget <= s.Used || len(o.Skills)+len(o.Tools)+len(o.Models) == 0 {
		return ""
	}
	b, _ := json.Marshal(o)
	return fmt.Sprintf("[Optional capabilities available for one follow-up: %s. Remaining task calls: %d. If needed reply ONLY with @use {\"skills\":[],\"tools\":[],\"model\":\"\",\"task\":\"next step\"}, choosing listed names. Do not invent permissions.]\n", b, s.Task.Budget-s.Used)
}

// The dispatcher may queue concurrent requests. Charge exactly once under
// the session lock, after rechecking permissions at execution time.
func (e *Engine) consume(id string, o Options, want *selection) error {
	if !subset(o.Skills, want.Skills) || !subset(o.Tools, want.Tools) ||
		want.Model != "" && !slices.Contains(o.Models, want.Model) {
		return errors.New("所选能力未授权或执行机不可用")
	}
	return e.store.UpdateSession(id, func(s *Session) error {
		if s.Task == nil || s.Task.Closed() || s.Used >= s.Task.Budget {
			return errors.New("任务未开放自主调用或已用完预算")
		}
		s.Used++
		return nil
	})
}

func parseSelection(text string) (*selection, error) {
	var want selection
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
