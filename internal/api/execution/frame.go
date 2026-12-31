package protocol

import (
	"errors"
	"strings"

	"loom/internal/api/resource"
	"loom/internal/api/storage"
)

// Frame is one WebSocket packet. A nil Index distinguishes terminal failures
// from status reports about input zero. Only register and sync carry Reports.
type Frame struct {
	Page     *int              `json:"page,omitempty"`
	Last     bool              `json:"last,omitempty"`
	Ready    bool              `json:"ready,omitempty"`
	Kind     string            `json:"kind"`
	ID       string            `json:"id,omitempty"`
	Type     string            `json:"type,omitempty"`
	Index    *int              `json:"index,omitempty"`
	Content  []Block           `json:"content,omitzero"`
	Snapshot *ExecutionRequest `json:"snapshot,omitempty"`
	Native   string            `json:"native_session_id,omitempty"`
	Record   *RecordMeta       `json:"record_meta,omitempty"`
	Result   *ResultMeta       `json:"result,omitempty"`

	State       string `json:"state,omitempty"`
	Error       string `json:"error,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	ResolvedCwd string `json:"resolved_cwd,omitempty"`
	Steer       bool   `json:"can_steer,omitempty"`

	Runtime   string             `json:"runtime_id,omitempty"`
	Instance  string             `json:"instance_id,omitempty"`
	Root      string             `json:"workspace_root,omitempty"`
	Harnesses []HarnessInfo      `json:"harnesses,omitempty"`
	Settings  *resource.Settings `json:"settings,omitempty"`
	Storage   *storage.Access    `json:"storage,omitempty"`
	Reports   []Frame            `json:"reports,omitempty"`
	*Load
}

type Load struct {
	Harness   string `json:"harness"`
	Running   int    `json:"running"`
	Limit     int    `json:"max_concurrency"`
	Queued    int    `json:"queued"`
	Idle      int    `json:"idle"`
	StartupMS int64  `json:"startup_ms"`
}

type Block struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Artifact string `json:"artifact_id,omitempty"`
}

type ResultMeta struct {
	NativeID string `json:"native_session_id,omitempty"`
	Model    string `json:"model,omitempty"`
	NumTurns int    `json:"num_turns,omitempty"`
	Usage    *Usage `json:"usage,omitempty"`
}

func Message(id, typ string, index int, text string, artifacts []string) Frame {
	blocks := make([]Block, 0, 1+len(artifacts))
	if text != "" {
		blocks = append(blocks, Block{Type: "text", Text: text})
	}
	for _, a := range artifacts {
		blocks = append(blocks, Block{Type: "artifact", Artifact: a})
	}
	return Frame{Kind: "message", ID: id, Type: typ, Index: &index, Content: blocks}
}

func (t ExecutionRequest) InputContent() []Block {
	if t.Content != nil {
		return t.Content
	}
	return Message(t.ID, "input", 0, t.Prompt, t.Artifacts).Content
}

func Input(t ExecutionRequest) Frame {
	index := 0
	f := Frame{Kind: "message", ID: t.ID, Type: "input", Index: &index, Content: t.InputContent()}
	t.Content = nil
	f.Native, f.Record = t.ResumeID, t.Record
	t.ID, t.Prompt, t.ResumeID, t.Record, t.Artifacts, t.Generation = "", "", "", nil, nil, 0
	f.Snapshot = &t
	return f
}

func (f Frame) Body() (string, []string, error) {
	var texts, files []string
	if f.Content == nil {
		return "", nil, errors.New("missing content")
	}
	for _, b := range f.Content {
		switch {
		case b.Type == "text" && b.Artifact == "":
			texts = append(texts, b.Text)
		case b.Type == "artifact" && b.Artifact != "" && b.Text == "":
			files = append(files, b.Artifact)
		default:
			return "", nil, errors.New("invalid content block")
		}
	}
	return strings.Join(texts, "\n"), files, nil
}

func (f Frame) DecodeInput() (ExecutionRequest, error) {
	var t ExecutionRequest
	if f.Kind != "message" || f.Type != "input" || f.ID == "" || f.Index == nil || *f.Index < 0 || f.Result != nil {
		return t, errors.New("invalid input frame")
	}
	text, files, err := f.Body()
	if err != nil {
		return t, err
	}
	if *f.Index == 0 {
		if f.Snapshot == nil || f.Snapshot.Harness == "" {
			return t, errors.New("missing snapshot or harness")
		}
		t = *f.Snapshot
		t.ResumeID, t.Record = f.Native, f.Record
	} else if f.Snapshot != nil || f.Native != "" || f.Record != nil || len(files) != 0 || text == "" {
		return t, errors.New("append requires text only")
	}
	if len(files) > 0 {
		t.Content = f.Content
	}
	t.ID, t.Prompt, t.Artifacts = f.ID, text, files
	return t, nil
}

func Status(id string, index int, state string) Frame {
	return Frame{Kind: "status", ID: id, Index: &index, State: state}
}
func (f Frame) Delta() bool { return f.Kind == "message" && f.Type == "delta" }
func (f Frame) Terminal() bool {
	return f.Kind == "message" && f.Type == "output" && f.Index != nil && *f.Index >= 0 && f.Content != nil ||
		f.Kind == "status" && f.Index == nil && (f.State == "failed" || f.State == "cancelled")
}

func End(id string, index int, r *Result, reason string, cancelled bool) Frame {
	var f Frame
	if !cancelled && reason == "" && r != nil && !r.IsError {
		f = Message(id, "output", index, r.Text, r.Artifacts)
	} else {
		f = Frame{Kind: "status", ID: id, State: "failed", Error: reason}
		if cancelled {
			f.State = "cancelled"
		} else if reason == "" {
			f.Error = "missing harness result"
			if r != nil && r.Text != "" {
				f.Error = r.Text
			}
		}
	}
	if r != nil {
		f.Result = &ResultMeta{NativeID: r.NativeID, Model: r.Model, NumTurns: r.NumTurns}
		if r.UsageReported || r.Usage != (Usage{}) {
			u := r.Usage
			f.Result.Usage = &u
		}
	}
	return f
}

// Outcome is shared by live delivery and receipt recovery. A delta is never an answer.
func (f Frame) Outcome() (*Result, error) {
	if !f.Terminal() {
		return nil, errors.New("missing terminal frame")
	}
	r := &Result{}
	if f.Result != nil {
		r.Model, r.NativeID, r.NumTurns = f.Result.Model, f.Result.NativeID, f.Result.NumTurns
		if f.Result.Usage != nil {
			r.UsageReported = true
			r.Usage = *f.Result.Usage
		}
	}
	if f.Kind == "status" {
		if f.Result == nil {
			r = nil
		}
		if f.ErrorCode == ErrNativeSessionUnavailable.Error() {
			return r, ErrNativeSessionUnavailable
		}
		return r, errors.New(firstError(f))
	}
	var err error
	r.Text, r.Artifacts, err = f.Body()
	return r, err
}

func firstError(f Frame) string {
	if f.Error != "" {
		return f.Error
	}
	if f.ErrorCode != "" {
		return f.ErrorCode
	}
	return f.State
}
