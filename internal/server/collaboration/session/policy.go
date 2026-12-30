package session

import "errors"

type Policy struct {
	Depth  int `json:"max_session_depth"`
	Limit  int `json:"max_auto_deliveries"`
	Grace  int `json:"offline_grace_seconds"`
	Recent int `json:"recent_history_limit"`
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
