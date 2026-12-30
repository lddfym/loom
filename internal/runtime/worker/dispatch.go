package worker

import (
	"context"

	"loom/internal/api/execution"
	"loom/internal/runtime/execution"
	"loom/internal/runtime/prepare"
	"loom/internal/runtime/scheduler"
)

// A route owns only the resources needed to reach and clean up an execution.
type route struct {
	*execution.Execution
	pool          *scheduler.Pool
	cancelPrepare context.CancelFunc
	cleanup       func()
}

func (c *Client) send(frames ...protocol.Frame) {
	if c.socket != nil {
		for _, f := range frames {
			if c.socket.Send(f) != nil {
				return
			}
		}
	}
}

func (c *Client) dispatch(f protocol.Frame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := f.ID
	j := c.routes[id]
	switch f.Kind {
	case "ack":
		delete(c.receipts, id)
	case "interrupt":
		if j != nil {
			if j.cancelPrepare != nil {
				j.cancelPrepare()
			} else {
				j.pool.Post(scheduler.Event{Kind: "interrupt", ID: id})
			}
		}
	case "message":
		t, err := f.DecodeInput()
		if err != nil {
			if id == "" || f.Index == nil || *f.Index < 0 {
				c.socket.Shutdown()
				return
			}
			r := protocol.Status(id, *f.Index, "rejected")
			r.Error = err.Error()
			c.send(r)
			return
		}
		if prior, ok := c.receipts[id]; ok {
			c.send(prior.Replay(f)...)
			return
		}
		if j != nil {
			c.send(j.Append(f, t.Prompt))
			return
		}
		if c.seen[id] || *f.Index != 0 {
			r := protocol.Status(id, *f.Index, "rejected")
			r.ErrorCode = "input_closed"
			if c.seen[id] {
				r.Error = "already acknowledged"
			}
			c.send(r)
			return
		}
		c.seen[id] = true
		ctx, cancel := context.WithCancel(c.life)
		j = &route{Execution: execution.New(f, t), pool: c.pools[t.Harness], cancelPrepare: cancel}
		c.routes[id] = j
		c.send(j.Reports()...)
		if j.pool == nil {
			cancel()
			c.finish(scheduler.Event{ID: id, Error: "unavailable harness"})
			return
		}
		c.wg.Add(1)
		go c.prepare(ctx, j)
	default:
		c.socket.Shutdown()
	}
}

func (c *Client) prepare(ctx context.Context, j *route) {
	defer c.wg.Done()
	t := &j.Request
	err := prepare.Input(ctx, c.root, t)
	var cleanup func()
	if err == nil && len(t.Artifacts) > 0 {
		cleanup, err = prepare.Files(ctx, t, c.store)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	j.cleanup = cleanup
	stopped := ctx.Err() != nil
	j.cancelPrepare()
	j.cancelPrepare = nil
	if stopped {
		c.finish(scheduler.Event{ID: t.ID, Cancelled: true})
		return
	}
	if err != nil {
		c.finish(scheduler.Event{ID: t.ID, Error: err.Error()})
		return
	}
	j.pool.Post(scheduler.Event{Kind: "execute", ID: t.ID, Run: j.Execution})
}

func (c *Client) finish(e scheduler.Event) {
	j := c.routes[e.ID]
	r, changes := j.Finish(e.Result, e.Error, e.Cancelled)
	r.End.ErrorCode = e.ErrorCode
	if e.ErrorCode == protocol.ErrNativeSessionUnavailable.Error() {
		// The adapter guarantees that no input reached the native session.
		for i := range changes {
			if changes[i].State == "unknown" {
				changes[i].State = "rejected"
				r.Inputs[*changes[i].Index] = changes[i]
			}
		}
	}
	delete(c.routes, e.ID)
	c.receipts[e.ID] = r
	c.send(changes...)
	c.send(r.End)
	if j.cleanup != nil {
		c.wg.Add(1)
		go func() { defer c.wg.Done(); j.cleanup() }()
	}
}

func (c *Client) emit(e scheduler.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e.Kind == "stats" {
		c.stats[e.Stats.Harness] = *e.Stats
		return
	}
	j := c.routes[e.ID]
	if j == nil {
		return
	}
	switch e.Kind {
	case "running", "queued":
		c.send(j.Phase(e.Kind, e.Steer)...)
	case "delivered", "rejected":
		c.send(j.Delivery(e.InputID, e.Kind, e.Error)...)
	case "text":
		c.send(j.Delta(e.Text))
	case "finished":
		c.finish(e)
	}
}
