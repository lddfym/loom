package harness

import (
	"bufio"
	"encoding/json"
	"slices"
	"time"

	"loom/internal/api/resource"
	"loom/internal/runtime/procutil"
)

// Query only the selected binary, in its configured environment. A failed
// probe leaves the inventory empty. A configured allow-list can only narrow it.
func DiscoverModels(spec *Spec) {
	allowed := spec.Models
	spec.Models = nil
	spec.Profiles = map[string]resource.Model{}
	add := func(id string, m resource.Model) {
		if id == "" || len(allowed) > 0 && !slices.Contains(allowed, id) {
			return
		}
		if _, ok := spec.Profiles[id]; ok {
			return
		}
		spec.Models = append(spec.Models, id)
		spec.Profiles[id] = m
	}
	args := slices.Clone(spec.Args)
	switch spec.Type {
	case "codex":
		args = append(args, "app-server")
	case "claude":
		args = append(args, "-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json")
	default:
		return
	}
	cmd := Command(*spec, OpenOptions{}, args)
	procutil.SetProcessGroup(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	defer out.Close()
	if cmd.Start() != nil {
		return
	}
	timeout := time.AfterFunc(8*time.Second, func() { procutil.Kill(cmd) })
	defer func() {
		in.Close()
		timeout.Stop()
		procutil.Terminate(cmd)
		kill := time.AfterFunc(time.Second, func() { procutil.Kill(cmd) })
		cmd.Wait()
		kill.Stop()
		if !procutil.Gone(cmd) {
			procutil.Kill(cmd)
		}
	}()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(nil, 8<<20)
	send := json.NewEncoder(in)
	if spec.Type == "claude" {
		send.Encode(map[string]any{"type": "control_request", "request_id": "inventory", "request": map[string]any{"subtype": "initialize"}})
		for scanner.Scan() {
			var v struct {
				Response struct {
					ID       string `json:"request_id"`
					Response struct {
						Models []struct {
							Value, DisplayName, ResolvedModel string
							SupportedEffortLevels             []string
						}
					}
				}
			}
			if json.Unmarshal(scanner.Bytes(), &v) != nil || v.Response.ID != "inventory" {
				continue
			}
			for _, m := range v.Response.Response.Models {
				add(m.Value, resource.Model{Name: m.DisplayName, ResolvedModel: m.ResolvedModel, Efforts: m.SupportedEffortLevels})
			}
			return
		}
		return
	}
	send.Encode(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"clientInfo": map[string]string{"name": "loom", "version": "1"}}})
	var cursor *string
	for scanner.Scan() {
		var v struct {
			ID     int
			Error  json.RawMessage
			Result struct {
				NextCursor *string
				Data       []struct {
					Model, ID, DisplayName, DefaultReasoningEffort string
					Hidden, IsDefault                              bool
					InputModalities                                []string
					SupportedReasoningEfforts                      []struct{ ReasoningEffort string }
				}
			}
		}
		if json.Unmarshal(scanner.Bytes(), &v) != nil || v.ID == 0 {
			continue
		}
		if len(v.Error) > 0 {
			return
		}
		switch v.ID {
		case 1:
			send.Encode(map[string]string{"method": "initialized"})
		case 2:
			for _, m := range v.Result.Data {
				if m.Hidden {
					continue
				}
				id := m.Model
				if id == "" {
					id = m.ID
				}
				p := resource.Model{Name: m.DisplayName, Modalities: m.InputModalities}
				for _, level := range m.SupportedReasoningEfforts {
					if level.ReasoningEffort != "" {
						p.Efforts = append(p.Efforts, level.ReasoningEffort)
					}
				}
				if slices.Contains(p.Efforts, m.DefaultReasoningEffort) {
					p.DefaultEffort = m.DefaultReasoningEffort
				}
				add(id, p)
				if m.IsDefault && spec.DefaultModel == "" && slices.Contains(spec.Models, id) {
					spec.DefaultModel = id
				}
			}
			cursor = v.Result.NextCursor
			if cursor == nil || *cursor == "" {
				return
			}
		default:
			continue
		}
		if send.Encode(map[string]any{"id": 2, "method": "model/list", "params": map[string]any{"cursor": cursor}}) != nil {
			return
		}
	}
}
