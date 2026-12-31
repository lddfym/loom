package collaboration

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"loom/internal/server/collaboration/member/ai"
	"loom/internal/server/collaboration/session"
)

// Freeze metadata at assembly. No plugin callbacks are needed to inspect
// policy choices or commit the version of an in-flight input.
type interactionPolicy struct {
	ai.Interaction
	id   string
	tool *ai.SendTool
}

func (p *interactionPolicy) ID() string             { return p.id }
func (p *interactionPolicy) SendTool() *ai.SendTool { return p.tool }

type contextPolicy struct {
	ai.ContextSelection
	id string
}

func (p *contextPolicy) ID() string { return p.id }

// Options register immutable implementations at construction. A session can
// change its selection, but a submitted input always keeps its original IDs.
type PolicyOption func(*Workspace)

func WithInteraction(v ai.Interaction) PolicyOption {
	return func(e *Workspace) {
		id := v.ID()
		if id == "" || e.interactions[id] != nil {
			panic("invalid or duplicate interaction policy")
		}
		p := &interactionPolicy{Interaction: v, id: id}
		if tool := v.SendTool(); tool != nil {
			if tool.NewArguments == nil {
				panic("missing tool argument factory")
			}
			frozen := *tool
			p.tool = &frozen
		}
		if e.interaction == nil {
			e.interaction = p
		}
		e.interactions[id] = p
	}
}
func WithContextSelection(v ai.ContextSelection) PolicyOption {
	return func(e *Workspace) {
		id := v.ID()
		if id == "" || e.selections[id] != nil {
			panic("invalid or duplicate context policy")
		}
		p := &contextPolicy{ContextSelection: v, id: id}
		if e.selection == nil {
			e.selection = p
		}
		e.selections[id] = p
	}
}

func WithCoordination(v ai.Coordination) PolicyOption {
	return func(e *Workspace) {
		id := v.ID()
		if id == "" || e.coordinators[id] != nil {
			panic("invalid or duplicate coordination policy")
		}
		e.coordinators[id] = v
		e.coordinationHelp[id] = v.Description()
	}
}

type PolicyChoices struct {
	CoordinationHelp                     map[string]string
	Coordinations                        []string
	Interactions, Selections             []string
	DefaultInteraction, DefaultSelection string
}

func (e *Workspace) PolicyChoices() PolicyChoices {
	return PolicyChoices{
		CoordinationHelp:   maps.Clone(e.coordinationHelp),
		Interactions:       slices.Sorted(maps.Keys(e.interactions)),
		Selections:         slices.Sorted(maps.Keys(e.selections)),
		Coordinations:      slices.Sorted(maps.Keys(e.coordinators)),
		DefaultInteraction: e.interaction.ID(), DefaultSelection: e.selection.ID(),
	}
}

func (e *Workspace) forPolicy(p session.Policy) (*Workspace, error) {
	if p.Coordination != "" && e.coordinators[p.Coordination] == nil {
		return nil, fmt.Errorf("未注册的协作策略 %q", p.Coordination)
	}
	view := *e
	if p.Interaction != "" {
		view.interaction = e.interactions[p.Interaction]
		if view.interaction == nil {
			return nil, fmt.Errorf("未注册的交互策略 %q", p.Interaction)
		}
	}
	if p.Selection != "" {
		view.selection = e.selections[p.Selection]
		if view.selection == nil {
			return nil, fmt.Errorf("未注册的上下文策略 %q", p.Selection)
		}
	}
	return &view, nil
}

func (s *Engine) SetPolicy(id string, v session.Policy) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if _, err := s.workspace.forPolicy(v); err != nil {
		return err
	}
	return s.change(id, func(p *Session) error {
		if v.Revision != p.Policy.Revision {
			return session.ErrConflict
		}
		v.Revision++
		if p.ParentID != "" && v.Depth != p.Policy.Depth {
			return errors.New("群深度请在根群设置")
		}
		p.Policy = v
		p.skipOffline(time.Now())
		return nil
	})
}
