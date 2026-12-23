package knowledge

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Conditions are explicit equality predicates, never guesses from free text.
func Conditions(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(",，\n", r) }) {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" || out[k] != "" {
			return nil, fmt.Errorf("条件需要唯一的 名称=值，收到 %q", pair)
		}
		out[k] = v
	}
	return out, nil
}

type Evidence struct {
	Key         string `json:"key"`
	Source      string `json:"source"`
	Scope       string `json:"scope"`
	Description string `json:"description"`
	When        string `json:"when,omitempty"`
	Value       string `json:"value,omitempty"`
	Notice      string `json:"notice,omitempty"`
}

// Resolve looks up the current rule only after visibility and conditions match.
// A hit selects its whole topic, so a ranking cutoff cannot hide a conflict.
func (r Resources) Resolve(query string, grants []string, facts map[string]string) []Evidence {
	hits := r.Knowledge.Search(query, grants)
	var out []Evidence
	seen := map[string]bool{}
	for _, hit := range hits {
		if len(seen) >= 5 {
			break
		}
		if hit.Topic == "" {
			seen["entry:"+hit.Key] = true
			out = append(out, Evidence{Key: hit.Key, Source: hit.Source, Scope: hit.Scope, Description: hit.Description})
			continue
		}
		if seen["topic:"+hit.Topic] {
			continue
		}
		seen["topic:"+hit.Topic] = true
		group := r.resolveTopic(hit.Topic, grants, facts)
		out = append(out, group...)
	}
	return out
}

func (r Resources) resolveTopic(topic string, grants []string, facts map[string]string) []Evidence {
	var keys []string
	for k, v := range r.Knowledge {
		if v.Topic == topic && r.Knowledge.Visible(k, grants) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []Evidence
	var conditions []map[string]string
	for _, k := range keys {
		v := r.Knowledge[k]
		when, err := Conditions(v.When)
		if err != nil {
			continue
		}
		mismatch := false
		var missing []string
		for field, want := range when {
			if facts[field] == "" {
				missing = append(missing, field)
			} else if facts[field] != want {
				mismatch = true
			}
		}
		if mismatch {
			continue
		}
		item := Evidence{Key: k, Source: v.Source, Description: v.Description, Scope: v.Scope, When: v.When}
		if len(missing) > 0 {
			slices.Sort(missing)
			item.Notice = "请补充 " + strings.Join(missing, "、")
		} else {
			item.Value = strings.TrimSpace(r.Rules[v.Source])
			if item.Value == "" {
				item.Notice = "来源不可用，请核实后再判断"
			}
		}
		for i, prev := range out {
			if maps.Equal(conditions[i], when) && prev.Value != "" && item.Value != "" && prev.Value != item.Value {
				item.Notice = "同条件规则冲突，请维护者确认"
				out[i].Notice = item.Notice
			}
		}
		conditions = append(conditions, when)
		out = append(out, item)
	}
	if len(out) == 0 {
		return []Evidence{{Key: topic, Notice: "当前条件下没有可用规则"}}
	}
	return out
}

var link = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)

// Links extracts only explicit references, never a whole workflow as a query.
func Links(body string) string {
	var refs []string
	for _, m := range link.FindAllStringSubmatch(body, 16) {
		refs = append(refs, m[1])
	}
	return strings.Join(refs, " ")
}

// Applies requires all original conditions. More specific tasks may reuse
// the experience, but an unknown business condition is never a match.
func Applies(s string, facts map[string]string) bool {
	conditions, err := Conditions(s)
	if err != nil {
		return false
	}
	for k, v := range conditions {
		if facts[k] != v {
			return false
		}
	}
	return true
}
