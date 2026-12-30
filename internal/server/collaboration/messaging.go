package collaboration

import (
	"errors"
	"fmt"
	"loom/internal/server/collaboration/execution"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Block struct {
	Group     string `json:"session_id,omitempty"`
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	MemberID  string `json:"member_id,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	Artifact  string `json:"artifact_id,omitempty"`
}
type Delivery struct {
	MessageID string               `json:"message_id"`
	MemberID  string               `json:"member_id"`
	Agent     string               `json:"agent"`
	Order     int64                `json:"order"`
	Position  int64                `json:"position"`
	NewTurn   bool                 `json:"new_turn"`
	State     string               `json:"state"`
	Reason    string               `json:"reason,omitempty"`
	Attempt   string               `json:"execution_id,omitempty"`
	Index     int                  `json:"index"`
	Created   time.Time            `json:"created"`
	Job       execution.Assignment `json:"job"`
}
type plannedDelivery struct {
	MemberID string               `json:"member_id"`
	Job      execution.Assignment `json:"job"`
}
type Approval struct {
	Group     string            `json:"group,omitempty"`
	MessageID string            `json:"message_id"`
	Jobs      []plannedDelivery `json:"jobs,omitempty"`
	State     string            `json:"state"`
}

func (s *Session) NewMemberID() string {
	for {
		id := NewUUID()[:8]
		if id != s.HumanID && s.name(id) == "" {
			return id
		}
	}
}
func (s *Session) name(id string) string {
	for k, m := range s.Agents {
		if m.ID == id {
			return k
		}
	}
	return ""
}
func (s *Session) Publish(m Message) Message {
	if m.ID == "" {
		m.ID = NewUUID()
	}
	if m.Ts.IsZero() {
		m.Ts = time.Now().UTC()
	}
	s.LastSeq++
	m.Seq = s.LastSeq
	m.SessionID = s.ID
	s.History = append(s.History, m)
	return m
}
func (s *Session) message(id string) *Message {
	for i := range s.History {
		if s.History[i].ID == id {
			return &s.History[i]
		}
	}
	return nil
}
func (s *Session) delivery(mid, member string) *Delivery {
	for i := range s.Deliveries {
		d := &s.Deliveries[i]
		if d.MessageID == mid && d.MemberID == member {
			return d
		}
	}
	return nil
}
func (s *Session) deliver(m Message, j execution.Assignment, independent bool) {
	member := s.Agents[j.Agent]
	if s.delivery(m.ID, member.ID) != nil {
		return
	}
	s.LastOrder++
	j.Input = ""
	d := Delivery{MessageID: m.ID, MemberID: member.ID, Agent: j.Agent, Order: s.LastOrder, Position: s.LastOrder, Created: m.Ts, State: "pending", Job: j, NewTurn: independent}
	if member.Offline || s.timedOut(member, time.Now()) {
		d.State = "skipped"
		d.Reason = "offline"
	} else {
		s.resetIdle()
	}
	s.Deliveries = append(s.Deliveries, d)
}
func (s *Session) inbox() []*Delivery {
	var list []*Delivery
	for i := range s.Deliveries {
		d := &s.Deliveries[i]
		if d.State == "pending" {
			list = append(list, d)
		}
	}
	slices.SortStableFunc(list, func(a, b *Delivery) int { return int(a.Position - b.Position) })
	return list
}
func (s *Session) resetApprovals() {
	s.AutoCount = 0
	for i, a := range s.Approvals {
		if a.State == "waiting" {
			s.Approvals[i].State = "expired"
		}
	}
}

// Resolve addresses and references once. Only explicit, unquoted tokens in
// ordinary text are actionable. The original text remains available for display.
var marker = regexp.MustCompile("@群\\[[a-f0-9-]+\\]|`[^`]*`|@\\[[a-zA-Z0-9_-]+\\]|@[-_\\pL\\pN]+|\\[\\[#[0-9]+\\]\\]")

type markerRange struct{ start, end int }
type parsedMessage struct {
	text   string
	tokens []markerRange
	group  string
}

// Determine the transaction's group from the exact same unquoted tokens
// used to resolve members and references in the transaction.
func parseMessage(text string) parsedMessage {
	parsed := parsedMessage{text: text}
	offset := 0
	var fence string
	for _, line := range strings.SplitAfter(text, "\n") {
		base := offset
		offset += len(line)
		trim := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trim, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			fence = trim[:3]
			continue
		}
		if strings.HasPrefix(trim, ">") || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}

		for _, at := range marker.FindAllStringIndex(line, -1) {
			token := line[at[0]:at[1]]
			if token[0] == '`' || (at[0] > 0 && line[at[0]-1] == '\\') {
				continue
			}

			parsed.tokens = append(parsed.tokens, markerRange{base + at[0], base + at[1]})
			if strings.HasPrefix(token, "@群[") {
				parsed.group = token[len("@群[") : len(token)-1]
			}
		}
	}
	return parsed
}

func (msg parsedMessage) resolve(s *Session, snapshot *execution.Snapshot) ([]Block, []string, error) {
	var blocks []Block
	var targets []string
	var problem error
	model := snapshot != nil
	add := func(t string) {
		if t != "" {
			blocks = append(blocks, Block{Type: "text", Text: t})
		}
	}
	last := 0
	for _, pos := range msg.tokens {
		token := msg.text[pos.start:pos.end]
		var b Block
		if strings.HasPrefix(token, "@群[") {
			group := token[len("@群[") : len(token)-1]
			if !model || !slices.Contains(snapshot.Groups, group) {
				problem = errors.New("跨群发送由群负责人发起")
				continue
			}
			b = Block{Type: "group", Group: group}
		} else if token[0] == '@' {
			name := token[1:]
			byID := name[0] == '['
			if byID {
				name = s.name(name[1 : len(name)-1])
				if name == "" {
					problem = fmt.Errorf("无效成员 %s", token)
					continue
				}
			} else if pos.start > 0 && !strings.ContainsAny(msg.text[pos.start-1:pos.start], " \t\n") {
				continue
			}
			a, ok := s.Agents[name]
			if !ok {
				if !model && (pos.start == 0 || msg.text[pos.start-1] == '\n') {
					problem = fmt.Errorf("未知成员 %s", token)
				}
				continue
			}
			if model && !snapshot.AllowsMember(name, a.ID, byID) {
				problem = fmt.Errorf("成员 %s 不在本轮名单中", token)
				continue
			}
			b = Block{Type: "mention", MemberID: a.ID}
			if !slices.Contains(targets, name) {
				targets = append(targets, name)
			}
		} else {
			n, _ := strconv.ParseInt(token[3:len(token)-2], 10, 64)
			for _, m := range s.History {
				if m.Seq == n {
					b = Block{Type: "reference", MessageID: m.ID}
					break
				}
			}
			if b.Type == "" {
				problem = fmt.Errorf("引用不存在 %s", token)
				continue
			}
		}
		add(msg.text[last:pos.start])
		blocks = append(blocks, b)
		last = pos.end
	}
	add(msg.text[last:])
	return blocks, targets, problem
}
func (s *Session) send(in submission, mid string) (Message, error) {
	if s.Closed() {
		return Message{}, errors.New("会话已关闭，请先重开")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return Message{}, errors.New("消息为空")
	}
	// A scheduled send has a fixed recipient. Its text cannot redirect it
	// or reset the human participation budget.
	blocks := []Block{{Type: "text", Text: text}}
	var names []string
	if in.TriggerID == "" {
		var err error
		blocks, names, err = parseMessage(text).resolve(s, nil)
		if err != nil {
			return Message{}, err
		}
	}
	if len(names) == 0 {
		names = []string{in.Agent}
		if in.Agent == "" {
			names[0] = s.DefaultAgent
		}
	}
	for _, name := range names {
		if _, ok := s.Agents[name]; !ok {
			return Message{}, errors.New("未知成员")
		}
	}
	for _, id := range in.Artifacts {
		blocks = append(blocks, Block{Type: "artifact", Artifact: id})
	}
	if in.TriggerID == "" {
		s.resetApprovals()
	}
	m := s.Publish(Message{ID: mid, RequestID: mid, Sender: s.HumanID, Role: "user", Kind: "prompt", Text: text, Content: blocks, TriggerID: in.TriggerID})
	for i, name := range names {
		s.deliver(m, execution.Assignment{Agent: name, Primary: i == 0, Kind: "prompt", Artifacts: in.Artifacts}, in.NewTurn)
	}
	return m, nil
}
