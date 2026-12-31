package session

import "errors"

var ErrConflict = errors.New("协作设置已被其他人修改，请刷新后重试")

type Policy struct {
	Coordination string `json:"coordination,omitempty"`
	Revision     uint64 `json:"revision"`
	Interaction  string `json:"interaction,omitempty"`
	Selection    string `json:"context_selection,omitempty"`
	Depth        int    `json:"max_session_depth"`
	Limit        int    `json:"max_auto_deliveries"`
	Grace        int    `json:"offline_grace_seconds"`
	Recent       int    `json:"recent_history_limit"`
}

func DefaultPolicy() Policy { return Policy{Depth: 3, Limit: 30, Grace: 60} }
func (v *Policy) Validate() error {
	if v.Depth == 0 {
		v.Depth = DefaultPolicy().Depth
	}
	if v.Depth < 1 || v.Depth > 32 || v.Limit < 1 || v.Grace < 0 || v.Grace > 86400 || v.Recent < 0 || v.Recent > 100 {
		return errors.New("策略超出范围")
	}
	return nil
}
