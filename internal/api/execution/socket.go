package protocol

import (
	"context"
	"errors"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// One reader and one ordered writer per connection. Producers never write
// to the network under the registration or process-pool lock.
type Socket struct {
	*websocket.Conn
	context.Context
	out    chan Frame
	bulk   chan struct{}
	cancel context.CancelFunc
}

// Bound queued data without splitting the ordered wire stream. The remaining
// entries accommodate control messages and results during output bursts.
func newSocket(ctx context.Context, c *websocket.Conn, cancel context.CancelFunc) *Socket {
	return &Socket{Conn: c, Context: ctx, out: make(chan Frame, 1024), bulk: make(chan struct{}, 768), cancel: cancel}
}

func Connect(parent context.Context, c *websocket.Conn) *Socket {
	ctx, cancel := context.WithCancel(parent)
	s := newSocket(ctx, c, cancel)
	c.SetReadLimit(16 << 20)
	go s.writeLoop()
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		defer s.CloseNow()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				ping, stop := context.WithTimeout(ctx, 8*time.Second)
				err := c.Ping(ping)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return s
}

func (s *Socket) Shutdown() { s.cancel(); s.CloseNow() }

func (v Frame) bulk() bool {
	return v.Delta() || v.Kind == "message" && v.Type == "input" && v.Index != nil && *v.Index == 0
}

func (s *Socket) Send(v Frame) error {
	if s.Err() != nil {
		return s.Err()
	}
	// Leave headroom for control and terminal frames. Streaming producers
	// can slow down without blocking the pool event loop.
	if v.Kind == "inventory" && len(s.out) >= cap(s.out)/2 {
		return nil
	}
	if v.Delta() && len(s.bulk) >= cap(s.bulk) {
		return nil
	}
	if v.bulk() {
		select {
		case s.bulk <- struct{}{}:
		case <-s.Done():
			return s.Err()
		}
	}
	select {
	case s.out <- v:
		return nil
	default:
		// Never silently lose a control/receipt. A broken connection is
		// reconciled using the worker's unacknowledged results.
		s.cancel()
		return errors.New("runtime write queue overloaded")
	}
}

func (s *Socket) writeLoop() {
	for {
		select {
		case <-s.Done():
			return
		case v := <-s.out:
			if v.bulk() {
				<-s.bulk
			}
			ctx, stop := context.WithTimeout(s.Context, 8*time.Second)
			err := wsjson.Write(ctx, s.Conn, v)
			stop()
			if err != nil {
				s.cancel()
				return
			}
		}
	}
}

func (s *Socket) Receive() (Frame, error) {
	var f Frame
	err := wsjson.Read(s.Context, s.Conn, &f)
	if err != nil {
		s.cancel()
	}
	return f, err
}
