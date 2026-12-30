// Package storage contains the wire format. Producers assign immutable IDs.
package storage

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

type RecordID struct {
	StreamID string
	Seq      uint64
}

var ErrID = errors.New("invalid record ID")

func (id RecordID) MarshalText() ([]byte, error) {
	if id.StreamID == "" || id.Seq == 0 {
		return nil, ErrID
	}
	return []byte(id.StreamID + "-" + strconv.FormatUint(id.Seq, 10)), nil
}
func (id *RecordID) UnmarshalText(b []byte) error {
	s := string(b)
	i := strings.LastIndexByte(s, '-')
	if i < 1 || i+1 == len(s) || s[i+1] < '1' || s[i+1] > '9' {
		return ErrID
	}
	n, err := strconv.ParseUint(s[i+1:], 10, 64)
	if err != nil {
		return ErrID
	}
	*id = RecordID{s[:i], n}
	return nil
}

type Record struct {
	ID         RecordID        `json:"id"`
	ObservedAt time.Time       `json:"observed_at"`
	Direction  string          `json:"direction"`
	Meta       json.RawMessage `json:"meta"`
	Data       json.RawMessage `json:"data"`
}
type Batch struct {
	Group   string     `json:"group"`
	Created time.Time  `json:"group_created_at"`
	Records []Record   `json:"records"`
	Last    []RecordID `json:"last_ids,omitempty"`
}
type Artifact struct {
	Storage string `json:"storage_id"`
	ID      string `json:"artifact_id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Type    string `json:"media_type"`
	State   string `json:"state"`
}
