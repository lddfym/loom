package worker

import (
	"os/exec"
	"slices"
	"strings"
	"time"

	"loom/internal/api/execution"
	"loom/internal/api/resource"
	"loom/internal/runtime/harness"
)

func inventory(locals map[string]harness.Local, primary string) []resource.Harness {
	var report []resource.Harness
	_, pubErr := exec.LookPath("loom-storage")
	for name, l := range locals {
		report = append(report, resource.Harness{
			Publisher: pubErr == nil, Name: name, Primary: name == primary, QueueLimit: l.Limit(), Tools: l.Tools,
			DefaultLimit: max(1, l.MaxConcurrency),
			Stats:        resource.Stats{Harness: name, Limit: max(1, l.MaxConcurrency)},
			IdleTimeout:  l.IdleTimeout, Capabilities: l.Adapter.Capabilities(),
			Models: l.Adapter.Models(), DefaultModel: l.DefaultModel, Profiles: l.Profiles,
		})
	}
	slices.SortFunc(report, func(a, b resource.Harness) int { return strings.Compare(a.Name, b.Name) })
	return report
}

// Load is diagnostic. Submission capacity is released by status, never a timer.
func (c *Client) reportLoad(socket *protocol.Socket) {
	defer c.wg.Done()
	last := map[string]resource.Stats{}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		c.mu.Lock()
		if c.socket != socket {
			c.mu.Unlock()
			return
		}
		for name, s := range c.stats {
			if last[name] == s {
				continue
			}
			last[name] = s
			c.send(protocol.Frame{Kind: "inventory", Load: &protocol.Load{Harness: name, Running: s.Used, Limit: s.Limit, Idle: s.Idle, Queued: s.Queued, StartupMS: s.StartupMS}})
		}
		c.mu.Unlock()
		select {
		case <-socket.Done():
			return
		case <-tick.C:
		}
	}
}
