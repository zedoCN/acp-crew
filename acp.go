package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"slices"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

type config struct {
	dir       string
	command   []string
	allowOnce bool
}

type agent struct {
	w         *worker
	allowOnce bool
	conn      *acp.ClientSideConnection
	sid       acp.SessionId
	cmd       *exec.Cmd
	input     io.WriteCloser
	exited    chan struct{}
	killTree  func()
}

func (cfg config) launch(ctx context.Context, w *worker) (*agent, *acp.SessionConfigOptionSelect, error) {
	cmd := exec.Command(cfg.command[0], cfg.command[1:]...)
	cmd.Dir = cfg.dir
	// Stdout is reserved for ACP. Worker diagnostics can contain private prompts.
	setupProcess(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, nil, err
	}
	killTree, err := ownProcess(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, nil, err
	}
	a := &agent{w: w, input: in, cmd: cmd, exited: make(chan struct{}), allowOnce: cfg.allowOnce, killTree: killTree}
	a.conn = acp.NewClientSideConnection(a, in, out)
	a.conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	go func() { _ = cmd.Wait(); close(a.exited) }()
	initCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// Workers inherit the process environment. Offer no extra client capabilities.
	init, err := a.conn.Initialize(initCtx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber})
	if err != nil {
		a.close()
		return nil, nil, fmt.Errorf("ACP initialize: %w", err)
	}
	if init.ProtocolVersion != acp.ProtocolVersionNumber {
		a.close()
		return nil, nil, fmt.Errorf("unsupported ACP version %v", init.ProtocolVersion)
	}
	s, err := a.conn.NewSession(initCtx, acp.NewSessionRequest{Cwd: cfg.dir})
	if err != nil {
		a.close()
		return nil, nil, fmt.Errorf("ACP session/new: %w", err)
	}
	a.sid = s.SessionId
	return a, modelOption(s.ConfigOptions), nil
}

func modelOption(options []acp.SessionConfigOption) *acp.SessionConfigOptionSelect {
	for _, opt := range options {
		s := opt.Select
		if s != nil && (s.Id == "model" || (s.Category != nil && *s.Category == acp.SessionConfigOptionCategoryModel)) {
			return s
		}
	}
	return nil
}

func modelIDs(s *acp.SessionConfigOptionSelect) []string {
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

func (cfg config) open(ctx context.Context, model string, w *worker) (session, string, error) {
	a, opt, err := cfg.launch(ctx, w)
	if err != nil {
		return nil, "", err
	}
	if model != "" {
		if opt == nil {
			a.close()
			return nil, "", errors.New("agent does not advertise a model selector; omit model to use its default")
		}
		if string(opt.CurrentValue) != model {
			if !slices.Contains(modelIDs(opt), model) {
				a.close()
				return nil, "", fmt.Errorf("unavailable model %q; check acp-crew models", model)
			}
			selectCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			reply, err := a.conn.SetSessionConfigOption(selectCtx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
				SessionId: a.sid, ConfigId: opt.Id, Value: acp.SessionConfigValueId(model),
			}})
			if err != nil {
				a.close()
				return nil, "", fmt.Errorf("model selection failed: %w", err)
			}
			opt = modelOption(reply.ConfigOptions)
			if opt == nil || string(opt.CurrentValue) != model {
				a.close()
				return nil, "", errors.New("agent did not confirm requested model; no prompt sent")
			}
		}
	}
	if opt != nil {
		model = string(opt.CurrentValue)
	}
	return a, model, nil
}

func (a *agent) done() <-chan struct{} { return a.conn.Done() }

func (a *agent) prompt(ctx context.Context, msg string) (string, error) {
	type result struct {
		reply acp.PromptResponse
		err   error
	}
	replies := make(chan result, 1)
	go func() {
		r, err := a.conn.Prompt(context.Background(), acp.PromptRequest{SessionId: a.sid, Prompt: []acp.ContentBlock{acp.TextBlock(msg)}})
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
