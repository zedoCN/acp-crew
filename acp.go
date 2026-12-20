package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

type config struct {
	settings
	dir       string
	command   []string
	allowOnce bool
}

type agent struct {
	dir       string
	info      acp.InitializeResponse
	w         *worker
	allowOnce bool
	conn      *acp.ClientSideConnection
	sid       acp.SessionId
	cmd       *exec.Cmd
	input     io.WriteCloser
	exited    chan struct{}
	killTree  func()
}

func (cfg config) connect(ctx context.Context, w *worker) (*agent, error) {
	cmd := exec.Command(cfg.command[0], cfg.command[1:]...)
	cmd.Dir = cfg.dir
	// Stdout is reserved for ACP. Worker diagnostics can contain private prompts.
	setupProcess(cmd)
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
	killTree, err := ownProcess(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, err
	}
	a := &agent{dir: cfg.dir, w: w, input: in, cmd: cmd, exited: make(chan struct{}), allowOnce: cfg.allowOnce, killTree: killTree}
	a.conn = acp.NewClientSideConnection(a, in, out)
	a.conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	go func() { _ = cmd.Wait(); close(a.exited) }()
	initCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// Workers inherit the process environment. Offer no extra client capabilities.
	init, err := a.conn.Initialize(initCtx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber})
	if err != nil {
		a.close()
		return nil, fmt.Errorf("ACP initialize: %w", err)
	}
	if init.ProtocolVersion != acp.ProtocolVersionNumber {
		a.close()
		return nil, fmt.Errorf("unsupported ACP version %v", init.ProtocolVersion)
	}
	a.info = init
	return a, nil
}

func option(options []acp.SessionConfigOption, key string) *acp.SessionConfigOptionSelect {
	for _, opt := range options {
		s := opt.Select
		if s != nil && (string(s.Id) == key || (s.Category != nil && (string(*s.Category) == key || key == "effort" && string(*s.Category) == "thought_level"))) {
			return s
		}
	}
	return nil
}

func optionIDs(s *acp.SessionConfigOptionSelect) []string {
	var ids []string
	add := func(opts []acp.SessionConfigSelectOption) {
		for _, opt := range opts {
			ids = append(ids, string(opt.Value))
		}
	}
	if s != nil {
		if opts := s.Options.Ungrouped; opts != nil {
			add(*opts)
		}
		if groups := s.Options.Grouped; groups != nil {
			for _, group := range *groups {
				add(group.Options)
			}
		}
	}
	return ids
}

func (a *agent) done() <-chan struct{} { return a.conn.Done() }

func (a *agent) prompt(ctx context.Context, msg message) (string, error) {
	blocks, err := msg.blocks(a.dir, a.info.AgentCapabilities.PromptCapabilities.Image)
	if err != nil {
		return "", err
	}
	type result struct {
		reply acp.PromptResponse
		err   error
	}
	replies := make(chan result, 1)
	go func() {
		r, err := a.conn.Prompt(context.Background(), acp.PromptRequest{SessionId: a.sid, Prompt: blocks})
		replies <- result{r, err}
	}()
	select {
	case r := <-replies:
		return string(r.reply.StopReason), r.err
	case <-ctx.Done():
		// Send a real session/cancel, even if the MCP caller is already gone.
		// Bound the wait for agents that have stopped reading stdin.
		go func() { _ = a.conn.Cancel(context.Background(), acp.CancelNotification{SessionId: a.sid}) }()
		select {
		case <-replies:
		case <-a.done():
		case <-time.After(time.Second):
		}
		return "cancelled", nil
	}
}

func (a *agent) close() {
	// Closing stdin signals EOF. A hung writer must not block escalation.
	go a.input.Close()
	select {
	case <-a.exited:
	case <-time.After(1200 * time.Millisecond):
		_ = a.cmd.Process.Kill()
	}
	a.killTree()
	<-a.exited
}

func (a *agent) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	if a.w == nil {
		return nil
	}
	u := n.Update
	switch {
	case u.AgentMessageChunk != nil:
		if t := u.AgentMessageChunk.Content.Text; t != nil {
			a.w.update(t.Text, "", "", false)
		}
	case u.ToolCall != nil:
		title := string(u.ToolCall.Kind)
		if u.ToolCall.Name != nil {
			title = *u.ToolCall.Name
		}
		a.w.update("", string(u.ToolCall.ToolCallId), title, false)
	case u.ToolCallUpdate != nil:
		title, _ := u.ToolCallUpdate.Name.Value()
		a.w.update("", string(u.ToolCallUpdate.ToolCallId), title, false)
	}
	return nil
}

func (a *agent) RequestPermission(_ context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if a.allowOnce && a.w != nil && a.w.ctx.Err() == nil {
		for _, opt := range p.Options {
			if opt.Kind == acp.PermissionOptionKindAllowOnce {
				return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: opt.OptionId}}}, nil
			}
		}
	}
	if a.w != nil {
		a.w.update("", "", "", true)
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
}
