// Package codex drives one persistent Codex App Server per isolated conversation.
package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"loom/internal/runtime/procutil"
)

type object = map[string]any
type frame struct {
	ID             json.RawMessage
	Method         string
	Result, Params json.RawMessage
	Error          *struct{ Message string }
	raw            json.RawMessage
}

// The conversation owns all requests. Only stdout draining runs independently.
// Separate RPC IDs from turn IDs: replies and notifications can interleave.
type rpc struct {
	cmd                 *exec.Cmd
	in                  io.WriteCloser
	out                 io.ReadCloser
	frames              chan frame
	stop, done          chan struct{}
	readErr, cleanupErr error
	next                int
}

func launch(cmd *exec.Cmd) (*rpc, error) {
	procutil.SetProcessGroup(cmd)
	stderr := &procutil.LockedBuffer{}
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	p := &rpc{cmd: cmd, in: in, out: out, frames: make(chan frame, 16), stop: make(chan struct{}), done: make(chan struct{})}
	go p.read(stderr)
	return p, nil
}

func (p *rpc) read(stderr *procutil.LockedBuffer) {
	defer close(p.done)
	defer close(p.frames)
	sc := bufio.NewScanner(p.out)
	sc.Buffer(nil, 32<<20)
scan:
	for sc.Scan() {
		var f frame
		f.raw = append(json.RawMessage(nil), sc.Bytes()...)
		if err := json.Unmarshal(f.raw, &f); err != nil {
			p.readErr = err
			break
		}
		select {
		case p.frames <- f:
		case <-p.stop:
			break scan
		}
	}
	if err := sc.Err(); err != nil {
		p.readErr = err
	}
	if p.readErr != nil {
		procutil.Kill(p.cmd)
	}
	waitErr := p.cmd.Wait()
	p.cleanupErr = procutil.Cleanup(p.cmd)
	p.readErr = fmt.Errorf("codex app-server closed: %w %s", errors.Join(io.ErrUnexpectedEOF, p.readErr, waitErr), stderr.Tail(1500))
}

func (p *rpc) close() error {
	close(p.stop)
	p.in.Close()
	select {
	case <-p.done:
		return p.cleanupErr
	case <-time.After(2 * time.Second):
	}
	procutil.Terminate(p.cmd)
	select {
	case <-p.done:
		return p.cleanupErr
	case <-time.After(time.Second):
	}
	procutil.Kill(p.cmd)
	p.out.Close()
	<-p.done
	return p.cleanupErr
}

func (p *rpc) write(v any) error {
	// Bound the write even if the child stops consuming stdin.
	timeout := time.AfterFunc(10*time.Second, func() { procutil.Kill(p.cmd) })
	defer timeout.Stop()
	return json.NewEncoder(p.in).Encode(v)
}
func (p *rpc) request(method string, params object) (string, error) {
	p.next++
	id := fmt.Sprint(p.next)
	return id, p.write(object{"id": p.next, "method": method, "params": params})
}

// Loom has no interactive approval UI. Never grant a server request by default.
func (p *rpc) deny(f frame) error {
	r := object{"id": f.ID}
	switch f.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		r["result"] = object{"decision": "decline"}
	default:
		r["error"] = object{"code": -32601, "message": "unsupported client request"}
	}
	return p.write(r)
}

func (p *rpc) call(ctx context.Context, method string, params object, result any, early *[]frame) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := p.request(method, params)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-p.frames:
			if !ok {
				return p.readErr
			}
			switch {
			case f.Method != "" && f.ID != nil:
				if err := p.deny(f); err != nil {
					return err
				}
			case f.Method != "":
				if early != nil {
					*early = append(*early, f)
				}
			case string(f.ID) == id:
				if f.Error != nil {
					return fmt.Errorf("%s: %s", method, f.Error.Message)
				}
				if result == nil {
					return nil
				}
				return json.Unmarshal(f.Result, result)
			}
		}
	}
}
