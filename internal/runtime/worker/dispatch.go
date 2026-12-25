package worker

import (
	"context"

	"loom/internal/api/execution"
	"loom/internal/runtime/prepare"
	"loom/internal/runtime/scheduler"
)

type job struct {
	cleanup func()
	pool    *scheduler.Pool
	state   string
	cancel  context.CancelFunc
	inputs  map[string]protocol.Frame
}

func (c *Client) send(f protocol.Frame) {
	if c.socket != nil {
		c.socket.Send(f)
	}
}
func (c *Client) dispatch(f protocol.Frame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := f.ID
	j := c.routes[id]
	switch f.Kind {
	case "ack":
		if _, ok := c.receipts[id]; ok {
			delete(c.receipts, id)
			c.seen[id] = false
		}
	case "execute":
		if id == "" || f.Request == nil {
			c.socket.Shutdown()
			return
		}
		if r, ok := c.receipts[id]; ok {
			c.send(r)
			return
		}
		if j != nil {
			c.send(protocol.Frame{ID: id, Kind: "status", State: j.state})
			return
		}
		if _, ok := c.seen[id]; ok {
			c.send(protocol.Frame{ID: id, Kind: "finished", Error: "execution already acknowledged"})
			return
		}
		c.seen[id] = true
		t := f.Request
		pool := c.pools[t.Harness]
		if pool == nil {
			c.finish(protocol.Frame{Kind: "finished", ID: id, Error: "unavailable harness"})
			return
		}
		ctx, cancel := context.WithCancel(c.life)
		j = &job{pool: pool, state: "preparing", cancel: cancel, inputs: map[string]protocol.Frame{}}
		c.routes[id] = j
		c.send(protocol.Frame{Kind: "status", ID: id, State: j.state})
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			err := prepare.Input(ctx, c.root, t)
			var cleanup func()
			if err == nil && len(t.Artifacts) > 0 {
				cleanup, err = prepare.Files(ctx, t, c.store)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			j.cleanup = cleanup
			if ctx.Err() != nil {
				c.finish(protocol.Frame{Kind: "finished", ID: id, Cancelled: true})
				return
			}
			cancel()
			j.cancel = nil
			if err != nil {
				c.finish(protocol.Frame{Kind: "finished", ID: id, Error: err.Error()})
				return
			}
			j.state = "queued"
			pool.Post(scheduler.Event{Kind: "execute", ID: id, Request: t})
		}()
	case "interrupt", "steer":
		reply := protocol.Frame{Kind: "control_result", ID: id, InputID: f.InputID, Op: f.Kind, State: "accepted"}
		if j == nil || f.Kind == "steer" && (j.state != "running" || f.InputID == "") {
			reply.State = "rejected"
			reply.Error = "target not running"
			c.send(reply)
			return
		}
		if f.Kind == "steer" {
			if prior, ok := j.inputs[f.InputID]; ok {
				if prior.Text != f.Text {
					reply.State = "rejected"
					reply.Error = "input conflict"
					c.send(reply)
				} else {
					c.send(prior)
				}
				return
			}
			reply.Text = f.Text
			j.inputs[f.InputID] = reply
		}
		c.send(reply)
		if j.cancel != nil {
			j.cancel()
			return
		}
		j.pool.Post(scheduler.Event{Kind: f.Kind, ID: id, InputID: f.InputID, Text: f.Text})
	}
}
func (c *Client) finish(f protocol.Frame) {
	if j := c.routes[f.ID]; j != nil {
		f.State = j.state
		for _, input := range j.inputs {
			if input.State == "accepted" {
				input.State = "rejected"
				input.Error = "turn ended before delivery"
				c.send(input)
			}
			f.Reports = append(f.Reports, input)
		}
		if j.cleanup != nil {
			c.wg.Add(1)
			go func() { defer c.wg.Done(); j.cleanup() }()
		}
		delete(c.routes, f.ID)
	}
	c.receipts[f.ID] = f
	c.send(f)
}
func (c *Client) emit(e scheduler.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j := c.routes[e.ID]
	f := protocol.Frame{ID: e.ID, Kind: e.Kind, Text: e.Text, Error: e.Error}
	switch e.Kind {
	case "running", "queued":
		if j == nil {
			return
		}
		j.state = e.Kind
		f.Kind = "status"
		f.State = e.Kind
		f.Steer = e.Steer
	case "delivered", "rejected":
		if j == nil {
			return
		}
		f.Kind = "control_result"
		f.InputID = e.InputID
		f.State = e.Kind
		f.Op = "steer"
		f.Text = j.inputs[e.InputID].Text
		j.inputs[e.InputID] = f
	case "text", "tool":
		f.Kind = "stream"
		f.Type = e.Kind
		f.Tool = e.Tool
	case "stats":
		f.Kind = "inventory"
		f.Stats = e.Stats
	case "finished":
		f.Cancelled = e.Cancelled
		f.Result = e.Result
		c.finish(f)
		return
	}
	c.send(f)
}
