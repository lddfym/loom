package knowledge

import (
	"strings"
	"testing"
)

func TestRulesByTopicAndVisibility(t *testing.T) {
	r := NewResources()
	r.Knowledge["a"] = Entry{Topic: "退款时限", Scope: "甲", When: "渠道=甲,期限=今年", Source: "policy-a", Terms: []string{"退款", "到账", "超时"}, Description: "退款"}
	r.Knowledge["b"] = Entry{Topic: "退款时限", Scope: "乙", When: "渠道=乙", Source: "policy-b", Description: "退款"}
	r.Knowledge["c"] = Entry{Topic: "退款时限", Scope: "甲", When: "期限=今年,渠道=甲", Source: "policy-c", Description: "退款", Private: true}
	r.Rules = map[string]string{"policy-a": "3天", "policy-b": "5天", "policy-c": "7天"}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	facts, err := Conditions("渠道=甲，期限=今年")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"退款", "何时到账", "超时了吗"} {
		result := r.Resolve(q, nil, facts)
		if len(result) != 1 || result[0].Value != "3天" || result[0].Notice != "" {
			t.Fatal(result)
		}
	}
	unknown := r.Resolve("到账", nil, nil)
	if len(unknown) != 2 || unknown[0].Value != "" || !strings.Contains(unknown[0].Notice, "渠道") {
		t.Fatal(unknown)
	}
	conflict := r.Resolve("超时", []string{"c"}, facts)
	if len(conflict) != 2 || !strings.Contains(conflict[0].Notice, "冲突") || conflict[1].Notice == "" || conflict[0].Source == conflict[1].Source {
		t.Fatal(conflict)
	}
	delete(r.Rules, "policy-a")
	if got := r.Resolve("退款", nil, facts); len(got) != 1 || got[0].Value != "" || got[0].Notice == "" {
		t.Fatal(got)
	}
}
