package config

// AgentSpec is a configured participant.
type AgentSpec struct {
	Profile          string `json:"profile,omitempty"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
	SystemPrompt     string `json:"system_prompt,omitempty"`
	SystemPromptFile string `json:"system_prompt_file,omitempty"`
}
