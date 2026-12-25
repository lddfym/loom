// Package knowledge manages reusable resources and their references.
// Search never opens a source or invokes a tool.
package knowledge

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Entry struct {
	Topic       string   `json:"topic,omitempty"`
	When        string   `json:"when,omitempty"`
	Description string   `json:"description"`
	Scope       string   `json:"scope"`
	Source      string   `json:"source"`
	Terms       []string `json:"terms"`
	Related     []string `json:"related"`
	Private     bool     `json:"private"`
}

type Index map[string]Entry

func (idx Index) Validate() error {
	for key, v := range idx {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(v.Description) == "" || strings.TrimSpace(v.Scope) == "" || strings.TrimSpace(v.Source) == "" {
			return errors.New("知识条目需要名称、说明、适用边界与出处")
		}
		if len(key) > 128 || len(v.Description)+len(v.Scope)+len(v.Source)+len(strings.Join(v.Terms, ","))+len(strings.Join(v.Related, ",")) > 4096 {
			return fmt.Errorf("知识条目 %s 过长，请引用来源", key)
		}
		if len(v.When) > 512 || len(v.Topic) > 128 || (v.When != "" && strings.TrimSpace(v.Topic) == "") {
			return fmt.Errorf("条目 %s 的规则主题或条件无效", key)
		}
		if _, err := Conditions(v.When); err != nil {
			return err
		}
		for _, link := range v.Related {
			if _, ok := idx[link]; !ok || link == key {
				return fmt.Errorf("%s 的关联条目 %q 无效", key, link)
			}
		}
	}
	return nil
}

type Hit struct {
	Key string `json:"key"`
	Entry
	score int
}

func (idx Index) Visible(key string, grants []string) bool {
	e, ok := idx[key]
	return ok && (!e.Private || slices.Contains(grants, key))
}

// Visibility is independent of ranking. A preference alone never matches an
// unrelated question. Related entries cannot reveal private identifiers.
func (idx Index) Search(query string, grants []string) []Hit {
	q := strings.ToLower(strings.TrimSpace(query))

	var out []Hit
	for key, e := range idx {
		if !idx.Visible(key, grants) {
			continue
		}
		score := 0
		for _, term := range append([]string{key, e.Topic}, e.Terms...) {
			term = strings.TrimSpace(strings.ToLower(term))
			if term != "" && strings.Contains(q, term) {
				score++
			}
		}
		if score == 0 && q != "" {
			if !strings.Contains(strings.ToLower(key+" "+e.Description+" "+e.Scope+" "+strings.Join(e.Terms, " ")), q) {
				continue
			}
			score = 1
		}
		if slices.Contains(grants, key) {
			score += 2
		}
		e.Related = slices.DeleteFunc(slices.Clone(e.Related), func(k string) bool { return !idx.Visible(k, grants) })
		out = append(out, Hit{key, e, score})
	}
	slices.SortFunc(out, func(a, b Hit) int {
		if n := cmp.Compare(b.score, a.score); n != 0 {
			return n
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}
