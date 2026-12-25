package execution

import (
	"errors"
	"time"
)

func Withdrawable(records []Execution, mid string) error {
	found := false
	for _, x := range records {
		if x.MessageID != mid || x.Kind != "prompt" {
			continue
		}
		found = true
		switch x.State {
		case "withdrawn", "pending":
		default:
			return errors.New("已提交执行或已结束，无法撤回")
		}
	}
	if !found {
		return errors.New("找不到可撤回的消息")
	}
	return nil
}

func (x *Execution) Withdraw() {
	x.State = "withdrawn"
	x.Error = ""
	x.Input, x.Original = "", ""
	x.Artifacts = nil
	t := time.Now().UTC()
	x.FinishedAt = &t
}
