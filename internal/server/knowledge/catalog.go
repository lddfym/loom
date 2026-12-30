package knowledge

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Resource is the operator's searchable view, rebuilt from authoritative
// sources. It is never used to grant an agent access to the content.
type Resource struct {
	Kind, Key, Description, Source, Scope string
	Terms, References                     []string
	Private                               bool
}

func References(body string) []string {
	var refs []string
	for _, m := range link.FindAllStringSubmatch(body, -1) {
		refs = append(refs, strings.TrimSpace(m[1]))
	}
	return refs
}

func (idx Index) CheckLinks(body string) error {
	for _, ref := range References(body) {
		if _, ok := idx[ref]; !ok {
			return fmt.Errorf("引用的知识 %q 不存在", ref)
		}
	}
	return nil
}

func (r Resources) Catalog(workflows []Workflow) []Resource {
	var out []Resource
	for key, e := range r.Knowledge {
		out = append(out, Resource{Kind: "knowledge", Key: key, Description: e.Description, Scope: strings.TrimSpace(e.Scope + " " + e.When), Terms: append([]string{e.Topic}, e.Terms...), References: e.Related, Source: e.Source, Private: e.Private})
	}
	for key := range r.Rules {
		out = append(out, Resource{Kind: "rules", Key: key, Source: "global", Scope: "按知识条目的条件引用"})
	}
	for key, body := range r.Skills {
		line, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
		out = append(out, Resource{Kind: "skills", Key: key, Description: line, References: References(body), Source: "global", Scope: "按助手授权"})
	}
	for key, desc := range r.Services {
		out = append(out, Resource{Kind: "services", Key: key, Description: desc, Source: "runtime", Scope: "按助手与执行机授权"})
	}
	for _, w := range workflows {
		out = append(out, Resource{Kind: "workflows", Key: w.Name, Description: w.Description, Scope: w.WhenToUse, Source: w.Source, References: References(w.Body)})
	}
	slices.SortFunc(out, func(a, b Resource) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Key, b.Key)) })
	return out
}
