package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

func current(opts []acp.SessionConfigOption, key string) string {
	if o := option(opts, key); o != nil {
		return string(o.CurrentValue)
	}
	return ""
}

// Each change can replace the entire option set. Re-read the next selector
// from the response, then confirm the final combination before prompting.
func (a *agent) configure(ctx context.Context, opts []acp.SessionConfigOption, in spawnInput) ([]acp.SessionConfigOption, error) {
	changes := []struct{ key, value string }{{"mode", in.Mode}, {"model", in.Model}, {"effort", in.Effort}}
	for _, change := range changes {
		key, value := change.key, change.value
		if value == "" || current(opts, key) == value {
			continue
		}
		o := option(opts, key)
		if o == nil {
			return nil, fmt.Errorf("agent does not advertise a %s selector", key)
		}
		if !slices.Contains(optionIDs(o), value) {
			return nil, fmt.Errorf("unavailable %s %q", key, value)
		}
		reply, err := a.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{
			ValueId: &acp.SetSessionConfigOptionValueId{SessionId: a.sid, ConfigId: o.Id, Value: acp.SessionConfigValueId(value)},
		})
		if err != nil {
			return nil, fmt.Errorf("select %s: %w", key, err)
		}
		opts = reply.ConfigOptions
	}
	for _, change := range changes {
		if change.value != "" && current(opts, change.key) != change.value {
			return nil, fmt.Errorf("agent did not confirm %s %q; no prompt sent", change.key, change.value)
		}
	}
	return opts, nil
}

func (cfg config) open(ctx context.Context, in spawnInput, w *worker) (*agent, selection, error) {
	servers, err := cfg.selectServers(in.Servers)
	if err != nil {
		return nil, selection{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	a, err := cfg.connect(ctx, w)
	if err != nil {
		return nil, selection{}, err
	}
	opts, err := a.start(ctx, in, servers)
	if err != nil {
		a.close()
		return nil, selection{}, err
	}
	return a, selection{SessionID: string(a.sid), Model: current(opts, "model"), Mode: current(opts, "mode"), Effort: current(opts, "effort"), Servers: in.Servers}, nil
}

func (a *agent) start(ctx context.Context, in spawnInput, servers []acp.McpServer) ([]acp.SessionConfigOption, error) {
	caps := a.info.AgentCapabilities
	for _, s := range servers {
		if s.Http != nil && !caps.McpCapabilities.Http {
			return nil, errors.New("agent does not support HTTP MCP servers")
		}
	}
	if len(in.Images) > 0 && !caps.PromptCapabilities.Image {
		return nil, errors.New("agent does not advertise image prompts")
	}
	if in.Resume != "" && !caps.LoadSession {
		return nil, errors.New("session/load unsupported")
	}
	if in.Fork != "" && caps.SessionCapabilities.Fork == nil {
		return nil, errors.New("session/fork unsupported")
	}
	if source := in.Resume + in.Fork; source != "" {
		if err := a.checkSource(ctx, source); err != nil {
			return nil, err
		}
	}
	var opts []acp.SessionConfigOption
	switch {
	case in.Resume != "":
		a.sid = acp.SessionId(in.Resume)
		// Playback notifications arrive while the worker is starting and are ignored.
		r, err := a.conn.LoadSession(ctx, acp.LoadSessionRequest{Cwd: a.dir, SessionId: a.sid, McpServers: servers})
		if err != nil {
			return nil, fmt.Errorf("session/load: %w", err)
		}
		opts = r.ConfigOptions
	case in.Fork != "":
		r, err := a.conn.UnstableForkSession(ctx, acp.UnstableForkSessionRequest{Cwd: a.dir, SessionId: acp.SessionId(in.Fork), McpServers: servers})
		if err != nil {
			return nil, fmt.Errorf("session/fork: %w", err)
		}
		if string(r.SessionId) == in.Fork {
			return nil, errors.New("fork returned original session ID")
		}
		a.sid, opts = r.SessionId, r.ConfigOptions
	default:
		r, err := a.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: a.dir, McpServers: servers})
		if err != nil {
			return nil, fmt.Errorf("session/new: %w", err)
		}
		a.sid, opts = r.SessionId, r.ConfigOptions
	}
	if a.sid == "" {
		return nil, errors.New("missing ACP session ID")
	}
	return a.configure(ctx, opts, in)
}

type savedSession struct {
	ID      string `json:"session_id"`
	Title   string `json:"title,omitempty"`
	Updated string `json:"updated_at,omitempty"`
}
type historyPage struct {
	Sessions []savedSession `json:"sessions"`
	Next     string         `json:"next_cursor,omitempty"`
}

func sameDirectory(x, y string) bool {
	x, y = filepath.Clean(x), filepath.Clean(y)
	return x == y || runtime.GOOS == "windows" && strings.EqualFold(x, y)
}

func (a *agent) history(ctx context.Context, cursor string) (historyPage, error) {
	if a.info.AgentCapabilities.SessionCapabilities.List == nil {
		return historyPage{}, errors.New("agent does not support session/list")
	}
	req := acp.ListSessionsRequest{Cwd: &a.dir}
	if cursor != "" {
		req.Cursor = &cursor
	}
	reply, err := a.conn.ListSessions(ctx, req)
	if err != nil {
		return historyPage{}, err
	}
	page := historyPage{Sessions: []savedSession{}}
	if reply.NextCursor != nil {
		page.Next = *reply.NextCursor
	}
	for _, s := range reply.Sessions {
		if !sameDirectory(s.Cwd, a.dir) {
			continue
		}
		item := savedSession{ID: string(s.SessionId)}
		if s.Title != nil {
			item.Title = *s.Title
		}
		if s.UpdatedAt != nil {
			item.Updated = *s.UpdatedAt
		}
		page.Sessions = append(page.Sessions, item)
	}
	return page, nil
}

// Reject IDs outside the operator's workspace, even if a client supplies one
// directly. Some agents ignore the cwd filter on session/list.
func (a *agent) checkSource(ctx context.Context, id string) error {
	var cursor string
	seen := map[string]bool{}
	for {
		if seen[cursor] || len(seen) >= 100 {
			return errors.New("cannot verify source session: pagination repeated or exceeded 100 pages")
		}

		seen[cursor] = true
		page, err := a.history(ctx, cursor)
		if err != nil {
			return err
		}
		for _, s := range page.Sessions {
			if s.ID == id {
				return nil
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	return errors.New("session not found in this working directory")
}
