package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	// atOnce is how many calls run at the same time. More wait their turn.
	atOnce = 8
	// goodbye is how long calls that still run have, once the client has closed the input.
	goodbye = 10 * time.Second
	// longest is how long a message may be, and largest how many a batch may have.
	longest, largest = 1 << 20, 100
)

// Serve answers the messages of in, one on a line, on out, until in ends. Calls run beside each other,
// so that a long one does not hold up the rest.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &pipe{server: s, out: out, stop: cancel, running: map[string]context.CancelFunc{}, turn: make(chan struct{}, atOnce)}
	// Nothing ends the reading of standard input, so that it goes on by itself when this ends.
	lines := make(chan line)
	go func() {
		defer close(lines)
		for r := bufio.NewReaderSize(in, 64<<10); ; {
			l := readLine(r)
			select {
			case lines <- l:
			case <-ctx.Done():
				return
			}
			if l.err != nil && !errors.Is(l.err, errLong) {
				return
			}
		}
	}()
	var bad error
reading:
	for {
		select {
		case l, more := <-lines:
			if !more {
				break reading
			}
			if errors.Is(l.err, errLong) {
				p.write(refuse(nil, notRequest, "The message is over 1 MB."))
				continue
			}
			if len(l.text) > 0 {
				p.take(ctx, l.text)
			}
			if l.err != nil && !errors.Is(l.err, io.EOF) {
				bad = l.err
			}
		case <-ctx.Done():
			break reading
		}
	}
	// A program that writes its questions and closes the input gets its answers, but not for long.
	ended := make(chan struct{})
	go func() { p.calls.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(goodbye):
	case <-ctx.Done():
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(goodbye):
		// Something does not hear that it should stop. The end of the program ends it.
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return errors.Join(bad, p.err)
}

type line struct {
	text []byte
	err  error
}

// errLong is a line that is too long. It was passed over.
var errLong = errors.New("the line is too long")

// readLine reads one line. The last one may have no end, and comes with io.EOF.
func readLine(r *bufio.Reader) line {
	var text []byte
	long := false
	for {
		part, err := r.ReadSlice('\n')
		if long = long || len(text)+len(part) > longest; !long {
			text = append(text, part...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if long && err == nil {
			err = errLong
		}
		return line{bytes.TrimSpace(text), err}
	}
}

// pipe is the client at the other end.
type pipe struct {
	server *Server
	stop   context.CancelFunc
	calls  sync.WaitGroup
	turn   chan struct{}

	// mu guards the fields below. Answers are written whole, one after another.
	mu  sync.Mutex
	out io.Writer
	err error
	// running are the requests without an answer yet, by their ids.
	running map[string]context.CancelFunc
}

// take does what a line asks.
func (p *pipe) take(ctx context.Context, text []byte) {
	if text[0] == '[' {
		p.calls.Go(func() { p.batch(ctx, text) })
		return
	}
	m, in, bad := read(text)
	switch {
	case bad != nil:
		p.write(bad)
	case m.Method == "notifications/cancelled":
		p.cancel(string(bytes.TrimSpace(in.RequestID)))
	case !m.asks():
	case m.Method != "tools/call":
		p.write(p.server.answer(ctx, m, in))
	default:
		ctx, cancel := context.WithCancel(ctx)
		p.mu.Lock()
		p.running[string(m.ID)] = cancel
		p.mu.Unlock()
		p.calls.Go(func() {
			defer cancel()
			r := p.inTurn(ctx, m, in)
			p.mu.Lock()
			_, wanted := p.running[string(m.ID)]
			delete(p.running, string(m.ID))
			p.mu.Unlock()
			// The client has forgotten the id of one that it gave up.
			if wanted {
				p.write(r)
			}
		})
	}
}

// inTurn answers a request once there is room for it.
func (p *pipe) inTurn(ctx context.Context, m *message, in *params) *reply {
	select {
	case p.turn <- struct{}{}:
		defer func() { <-p.turn }()
	case <-ctx.Done():
		// It never began, and it must not begin because somebody gave it up.
		return refuse(m.ID, internal, "The call was canceled before it began.")
	}
	if ctx.Err() != nil {
		return refuse(m.ID, internal, "The call was canceled before it began.")
	}
	return p.server.answer(ctx, m, in)
}

// batch answers several messages with one, in their order.
func (p *pipe) batch(ctx context.Context, text []byte) {
	var all []json.RawMessage
	if json.Unmarshal(text, &all) != nil {
		p.write(refuse(nil, notJSON, "The message is not JSON."))
		return
	}
	if len(all) == 0 || len(all) > largest {
		p.write(refuse(nil, notRequest, "A batch has 1 to 100 messages."))
		return
	}
	replies := []*reply{}
	for _, one := range all {
		m, in, bad := read(one)
		if bad != nil {
			replies = append(replies, bad)
		} else if m.asks() {
			replies = append(replies, p.inTurn(ctx, m, in))
		}
	}
	if len(replies) > 0 {
		p.write(replies)
	}
}

// cancel ends the call that a request made.
func (p *pipe) cancel(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if stop := p.running[id]; stop != nil {
		delete(p.running, id)
		stop()
	}
}

// write sends one message. Nothing else is ever written to the client.
func (p *pipe) write(v any) {
	text := append(encode(v), '\n')
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return
	}
	if _, p.err = p.out.Write(text); p.err != nil {
		// Nobody listens any more.
		p.stop()
	}
}
