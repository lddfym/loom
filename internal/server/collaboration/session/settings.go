package session

import (
	"errors"
	"loom/internal/server/knowledge"
	"strings"
)

// Settings is embedded in Session. Its fields are edited together,
// independently of execution state, message history and member bindings.
type Settings struct {
	Accepted   bool   `json:"accepted,omitempty"`
	Business   string `json:"business,omitempty"`
	Conditions string `json:"conditions,omitempty"`
	Budget     int    `json:"budget,omitempty"`
	Goal       string `json:"goal"`
	Owner      string `json:"owner"`
	Acceptance string `json:"acceptance"`
	Status     string `json:"status"`
	Result     string `json:"result,omitempty"`
}

func (v Settings) Closed() bool { return v.Status == "closed" }
func (t *Settings) Validate(members map[string]string) error {
	t.Conditions = strings.TrimSpace(t.Conditions)
	t.Owner = strings.TrimSpace(t.Owner)
	t.Business = strings.TrimSpace(t.Business)
	if t.Budget < 0 || t.Budget > 100 || len(t.Business) > 128 || len(t.Conditions) > 512 {
		return errors.New("业务、条件或自主调用预算无效")
	}
	if conditions, err := knowledge.Conditions(t.Conditions); conditions["业务"] != "" {
		return errors.New("请单独填写业务")
	} else if err != nil {
		return err
	}
	t.Goal = strings.TrimSpace(t.Goal)
	t.Result = strings.TrimSpace(t.Result)
	t.Acceptance = strings.TrimSpace(t.Acceptance)
	if _, ok := members[t.Owner]; t.Owner != "" && !ok {
		return errors.New("负责人必须是当前会话成员")
	}
	switch t.Status {
	case "active", "closed":
	default:
		return errors.New("未知会话状态")
	}
	if t.Accepted && (!t.Closed() || t.Result == "") {
		return errors.New("请填写结果并关闭会话后再确认验收")
	}
	return nil
}
