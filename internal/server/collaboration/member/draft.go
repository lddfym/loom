package member

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"loom/internal/server/collaboration/messaging"
)

// Directory resolves names at publication time. The optional scope further
// restricts model output to the addresses offered in the original input.
type Directory map[string]string

func (d Directory) Name(id string) string {
	for name, mid := range d {
		if mid == id {
			return name
		}
	}
	return ""
}

type Scope interface {
	AllowsMember(string, string, bool) bool
	AllowsGroup(string) bool
}

// A draft has one ordered source of truth. A mention in the body and
// delivery to a recipient are independent decisions.
type Draft struct {
	Parts      []Part
	Recipients []Address
	Group      string
	Invalid    error
}
type Address struct{ Name, ID string }
type Reference struct {
	Seq               int64
	Block, Start, End int
}
type Part struct {
	Text      string
	Mention   Address
	Group     string
	Reference *Reference
	File      int
}

func Literal(text string) Draft {
	if text == "" {
		return Draft{}
	}
	return Draft{Parts: []Part{{Text: text}}}
}
func (m Draft) Text() string {
	var b strings.Builder
	for _, part := range m.Parts {
		b.WriteString(part.Text)
	}
	return b.String()
}

func (a Address) resolve(d Directory, scope Scope) (string, error) {
	name := a.Name
	if a.ID != "" {
		if name != "" {
			return "", errors.New("成员地址不能同时指定姓名和 ID")
		}
		name = d.Name(a.ID)
	}
	if name == "" || d[name] == "" {
		return "", fmt.Errorf("未知成员 @%s%s", a.Name, a.ID)
	}
	if scope != nil && !scope.AllowsMember(name, d[name], a.ID != "") {
		return "", fmt.Errorf("成员 @%s 不在本轮名单中", name)
	}
	return name, nil
}

// Resolve binds addresses and reference positions inside the transaction.
// An AI cannot introduce a file grant through its final answer.
func (m Draft) Resolve(d Directory, history []messaging.Message, scope Scope, files []string) ([]messaging.Block, []string, error) {
	if m.Invalid != nil {
		return nil, nil, m.Invalid
	}
	if m.Group != "" && scope != nil && !scope.AllowsGroup(m.Group) {
		return nil, nil, errors.New("无效的跨群目标")
	}
	var targets []string
	for _, a := range m.Recipients {
		name, err := a.resolve(d, scope)
		if err != nil {
			return nil, nil, err
		}
		if !slices.Contains(targets, name) {
			targets = append(targets, name)
		}
	}
	var blocks []messaging.Block
	used := make([]bool, len(files))
	for _, p := range m.Parts {
		b := messaging.Block{Type: "text", Text: p.Text}
		if p.Mention != (Address{}) {
			name, err := p.Mention.resolve(d, scope)
			if err != nil {
				return nil, nil, err
			}
			b.Type, b.MemberID = "mention", d[name]
		}
		if p.Group != "" {
			if p.Group != m.Group || b.Type != "text" {
				return nil, nil, errors.New("无效的跨群目标或多个团队地址")
			}
			b.Type, b.Group = "group", p.Group
		}
		if ref := p.Reference; ref != nil {
			if b.Type != "text" || ref.Seq <= 0 {
				return nil, nil, errors.New("引用编号无效")
			}
			i := slices.IndexFunc(history, func(m messaging.Message) bool { return m.Seq == ref.Seq })
			if i < 0 {
				return nil, nil, fmt.Errorf("引用不存在 %s", p.Text)
			}
			b.Type, b.MessageID = "reference", history[i].ID
			b.SourceBlock, b.Start, b.End = ref.Block, ref.Start, ref.End
			if _, err := history[i].Excerpt(b); err != nil {
				return nil, nil, err
			}
		}
		if p.File != 0 && scope == nil {
			if b.Type != "text" || p.File < 1 || p.File > len(files) || used[p.File-1] {
				return nil, nil, fmt.Errorf("附件位置无效或重复 %s", p.Text)
			}
			b.Type, b.Artifact = "artifact", files[p.File-1]
			used[p.File-1] = true
		}
		blocks = append(blocks, b)
	}
	for i, id := range files {
		if !used[i] {
			blocks = append(blocks, messaging.Block{Type: "artifact", Artifact: id})
		}
	}
	return blocks, targets, nil
}
