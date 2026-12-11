package engine

import (
	"loom/internal/config"
	"loom/internal/domain"
	"loom/internal/workflow"
)

// workflowPrompt assembles the stable system prompt for one native thread.
func workflowPrompt(cfg *config.Config, sess *domain.Session, b domain.AgentBinding, wf domain.Workflow) string {
	return workflow.BuildSystemPrompt(workflow.PromptInput{
		Base:        cfg.SystemPrompt,
		SessionID:   sess.ID,
		Cwd:         sess.Cwd,
		Agent:       b.Agent.Name,
		Description: b.Agent.Description,
		Agents:      cfg.AgentNames(),
		Workflow:    wf,
		Delegation:  cfg.A2A.Enabled,
	})
}
