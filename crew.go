package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type state string

const (
	starting   state = "starting"
	running    state = "running"
	cancelling state = "cancelling"
	completed  state = "completed"
	cancelled  state = "cancelled"
	failed     state = "failed"
)

func (s state) active() bool { return s == starting || s == running || s == cancelling }

type selection struct {
	SessionID string   `json:"session_id,omitempty"`
	Model     string   `json:"model,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Effort    string   `json:"effort,omitempty"`
	Servers   []string `json:"requested_mcp_servers,omitempty"`
}

// Snapshot contains only the current turn, without raw tool arguments or reasoning.
type Snapshot struct {
	selection
	Closed bool   `json:"closed,omitempty"`
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Turn   int    `json:"turn"`
	State  state  `json:"state"`

	ElapsedMS int64  `json:"elapsed_ms"`
	ToolCalls int    `json:"tool_calls"`
	LastTool  string `json:"last_tool,omitempty"`
	Denied    int    `json:"denied_requests,omitempty"`
	Answer    string `json:"answer,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
	Stop      string `json:"stop_reason,omitempty"`
}

// One lock orders state transitions and snapshots across workers. Never perform
// process I/O under it. A broadcast channel avoids per-waiter goroutines.
type crew struct {
	mu       sync.Mutex
	agents   map[string]*worker
	seq      int
	limit    int
	cfg      config
	changed  chan struct{}
	stopping bool
}

type worker struct {
	crew    *crew
	view    Snapshot
	started time.Time
	answer  strings.Builder
	seen    map[string]bool
	source  string
	next    chan message
	ctx     context.Context
	stop    context.CancelFunc
	exited  chan struct{}
}

func newCrew(limit int, cfg config) *crew {
	return &crew{limit: limit, cfg: cfg, agents: make(map[string]*worker), changed: make(chan struct{})}
}

func (c *crew) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (w *worker) snapshotLocked(detail bool) Snapshot {
	s := w.view
	if s.State.active() {
		s.ElapsedMS = time.Since(w.started).Milliseconds()
	}
	if detail {
		s.Answer = w.answer.String()
	}
	return s
}

func (w *worker) startLocked(msg message, s state) Snapshot {
	w.view = Snapshot{ID: w.view.ID, Name: w.view.Name, selection: w.view.selection, Turn: w.view.Turn + 1, State: s}
	w.started = time.Now()
	w.answer.Reset()
	w.seen = make(map[string]bool)
	w.next <- msg
	w.crew.notifyLocked()
	return w.snapshotLocked(false)
}

func (c *crew) spawn(in spawnInput) (Snapshot, error) {
	if strings.TrimSpace(in.Prompt) == "" {
		return Snapshot{}, errors.New("prompt cannot be empty")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopping {
		return Snapshot{}, errors.New("server shutting down")
	}
	if in.Resume != "" && in.Fork != "" {
		return Snapshot{}, errors.New("choose either resume_session or fork_session")
	}
	source := in.Resume + in.Fork
	if source != "" {
		for _, w := range c.agents {
			if w.view.SessionID == source || w.source == source {
				return Snapshot{}, errors.New("session in use, close its worker first")
			}
		}
	}
	if _, err := c.cfg.selectServers(in.Servers); err != nil {
		return Snapshot{}, err
	}
	if len(c.agents) >= c.limit {
		return Snapshot{}, fmt.Errorf("worker limit %d reached; use agent_close to release a slot", c.limit)
	}
	c.seq++
	id := fmt.Sprintf("a%d", c.seq)
	ctx, cancel := context.WithCancel(context.Background())
	w := &worker{crew: c, view: Snapshot{ID: id, Name: in.Name}, source: source, ctx: ctx, stop: cancel, exited: make(chan struct{}), next: make(chan message, 1)}
	c.agents[id] = w
	first := w.startLocked(message{in.Prompt, in.Images}, starting)
	go w.run(in)
	return first, nil
}

func (w *worker) run(in spawnInput) {
	defer close(w.exited)
	defer w.stop()
	c := w.crew
	s, actual, err := c.cfg.open(w.ctx, in, w)
	if err != nil {
		w.finish("", err)
		return
	}
	defer s.close()
	c.mu.Lock()
	w.view.selection = actual
	w.source = ""
	c.mu.Unlock()
	for {
		select {
		case <-s.done():
			w.finish("", errors.New("agent disconnected"))
			return
		case <-w.ctx.Done():
			w.finish("", w.ctx.Err())
			return
		case msg := <-w.next:
			c.mu.Lock()
			if w.ctx.Err() != nil {
				c.mu.Unlock()
				w.finish("", w.ctx.Err())
				return
			}
			w.view.State = running
			c.mu.Unlock()
			stop, err := s.prompt(w.ctx, msg)
			if !w.finish(stop, err) {
				return
			}
		}
	}
}

func (w *worker) finish(stop string, err error) bool {
	c := w.crew
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.notifyLocked()
	v := &w.view
	if v.State == completed && w.ctx.Err() != nil {
		return false
	}
	if v.State.active() {
		v.ElapsedMS = time.Since(w.started).Milliseconds()
	}
	v.Stop = stop
	switch {
	case w.ctx.Err() != nil || stop == "cancelled":
		v.State = cancelled
	case err != nil:
		v.State = failed
		v.Error = err.Error()
	case stop != "end_turn":
		v.State = failed
		v.Error = "agent stopped: " + stop
	default:
		v.State = completed
	}
	return v.State == completed
}

const maxAnswer = 64 << 10

func (w *worker) update(text, toolID, title string, denied bool) {
	w.crew.mu.Lock()
	defer w.crew.mu.Unlock()
	if w.view.State != running {
		return
	}
	if denied {
		w.view.Denied++
	}
	if toolID != "" {
		if !w.seen[toolID] {
			w.seen[toolID] = true
			w.view.ToolCalls++
		}
		if title != "" {
			w.view.LastTool = title
		}
	}
	if w.view.Truncated || text == "" {
		return
	}
	if n := maxAnswer - w.answer.Len(); len(text) > n {
		text = text[:n]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		w.view.Truncated = true
	}
	w.answer.WriteString(text)
}

func (c *crew) send(id string, msg message) (Snapshot, error) {
	if strings.TrimSpace(msg.text) == "" {
		return Snapshot{}, errors.New("prompt cannot be empty")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.agents[id]
	if w == nil {
		return Snapshot{}, fmt.Errorf("unknown agent %q", id)
	}
	if c.stopping || w.view.State != completed || w.ctx.Err() != nil {
		return Snapshot{}, fmt.Errorf("%s cannot accept a follow-up in state %s", id, w.view.State)
	}
	return w.startLocked(msg, running), nil
}

func (c *crew) list() []Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Snapshot, 0, len(c.agents))
	for _, w := range c.agents {
		out = append(out, w.snapshotLocked(false))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type Result struct {
	Agents   []Snapshot `json:"agents"`
	TimedOut bool       `json:"timed_out"`
}

// A wait observes specific turns. It must never silently switch to a later
// follow-up when another caller sends a message at the same time.
func (c *crew) wait(ctx context.Context, ids []string, all bool, timeout time.Duration) (Result, error) {
	if len(ids) == 0 {
		return Result{}, errors.New("provide at least one id")
	}
	seen := make(map[string]bool)
	for _, id := range ids {
		if seen[id] {
			return Result{}, fmt.Errorf("duplicate id %q", id)
		}
		seen[id] = true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	expired := timeout == 0
	turns := make(map[string]int)
	for {
		c.mu.Lock()
		ch := c.changed
		var result Result
		var ready []Snapshot
		for _, id := range ids {
			w := c.agents[id]
			if w == nil {
				c.mu.Unlock()
				return Result{}, fmt.Errorf("unknown or closed agent %q", id)
			}
			if turn, ok := turns[id]; ok && turn != w.view.Turn {
				c.mu.Unlock()
				return Result{}, fmt.Errorf("%s already moved past turn %d", id, turn)
			}
			turns[id] = w.view.Turn
			s := w.snapshotLocked(true)
			result.Agents = append(result.Agents, s)
			if !s.State.active() {
				ready = append(ready, s)
			}
		}
		c.mu.Unlock()
		if len(ready) == len(ids) || (!all && len(ready) > 0) {
			return Result{Agents: ready}, nil
		}
		if expired {
			result.TimedOut = true
			return result, nil
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-timer.C:
			expired = true
		case <-ch:
		}
	}
}

// Cancel keeps a readable result. Close additionally releases the slot.
func (c *crew) stop(id string, turn int, remove bool) (Snapshot, error) {
	c.mu.Lock()
	w := c.agents[id]
	if w == nil {
		c.mu.Unlock()
		return Snapshot{}, fmt.Errorf("unknown agent %q", id)
	}
	if turn != w.view.Turn {
		c.mu.Unlock()
		return Snapshot{}, fmt.Errorf("stale turn for %s", id)
	}
	if !remove && !w.view.State.active() {
		s := w.snapshotLocked(false)
		c.mu.Unlock()
		return s, nil
	}
	if w.view.State.active() {
		w.view.State = cancelling
	}
	w.stop()
	c.mu.Unlock()
	<-w.exited
	c.mu.Lock()
	defer c.mu.Unlock()
	if remove {
		delete(c.agents, id)
		c.notifyLocked()
	}
	result := w.snapshotLocked(false)
	result.Closed = remove
	return result, nil
}

func (c *crew) shutdown() {
	c.mu.Lock()
	c.stopping = true
	var workers []*worker
	for _, w := range c.agents {
		workers = append(workers, w)
		w.stop()
	}
	c.mu.Unlock()
	for _, w := range workers {
		<-w.exited
	}
}
