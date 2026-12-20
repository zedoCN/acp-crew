package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
)

type object = map[string]any

// TestPeer runs in a child process. Use plain JSON so both sides of the test
// don't depend on the same protocol encoder.
func TestPeer(t *testing.T) {
	if os.Args[len(os.Args)-1] != "crew-test-peer" {
		return
	}
	defer os.Exit(0)
	enc := json.NewEncoder(os.Stdout)
	reply := func(id json.RawMessage, result object) {
		enc.Encode(object{"jsonrpc": "2.0", "id": id, "result": result})
	}
	update := func(u object) {
		enc.Encode(object{"jsonrpc": "2.0", "method": "session/update", "params": object{"sessionId": "s", "update": u}})
	}
	model := "small"
	mode, effort := "build", "default"
	var received []string
	options := func() []object {
		extra := []object{{"name": "Default", "value": "default"}}
		if model == "big" {
			extra = append(extra, object{"name": "High", "value": "high"})
		}
		return []object{
			{"id": "mode", "type": "select", "name": "Mode", "currentValue": mode, "options": []object{{"name": "Plan", "value": "plan"}, {"name": "Build", "value": "build"}}},
			{"id": "thinking", "category": "thought_level", "type": "select", "name": "Effort", "currentValue": effort, "options": extra},
			{"id": "model", "type": "select", "name": "Model", "currentValue": model, "options": []object{
				{"name": "Small", "value": "small"}, {"name": "Big", "value": "big"}, {"name": "Ignored", "value": "ignored"},
			}}}
	}
	var pending json.RawMessage
	var previous string
	reader := bufio.NewScanner(os.Stdin)
	for reader.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Prompt                           []struct{ Text, Type, Data, MimeType string }
				ConfigId, Cwd, SessionId, Cursor string
				McpServers                       []struct{ Name string }
				Value                            string
			}
		}
		if json.Unmarshal(reader.Bytes(), &req) != nil {
			os.Exit(4)
		}
		for _, endpoint := range req.Params.McpServers {
			received = append(received, endpoint.Name)
		}
		switch req.Method {
		case "initialize":
			reply(req.ID, object{"protocolVersion": 1, "agentCapabilities": object{"loadSession": true, "promptCapabilities": object{"image": true}, "sessionCapabilities": object{"list": object{}, "fork": object{}}, "mcpCapabilities": object{"http": true}}})
		case "session/list":
			if req.Params.Cursor == "" {
				reply(req.ID, object{"sessions": []object{{"cwd": req.Params.Cwd + "/other", "sessionId": "outside"}}, "nextCursor": "2"})
			} else {
				reply(req.ID, object{"sessions": []object{{"cwd": req.Params.Cwd, "sessionId": "s", "title": "Saved"}}})
			}
		case "session/load", "session/fork":
			previous = "memory"
			update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "old replay"}})
			r := object{"configOptions": options()}
			if req.Method == "session/fork" {
				r["sessionId"] = "branch"
			}
			reply(req.ID, r)
		case "session/new":
			reply(req.ID, object{"sessionId": "s", "configOptions": options()})
		case "session/set_config_option":
			if req.Params.ConfigId == "mode" {
				mode = req.Params.Value
			}
			if req.Params.ConfigId == "thinking" {
				effort = req.Params.Value
			}
			if req.Params.Value == "big" {
				model = "big"
			}
			reply(req.ID, object{"configOptions": options()})
		case "session/prompt":
			text := req.Params.Prompt[0].Text
			if text == "inspect" {
				text = req.Params.SessionId + " " + strings.Join(received, ",")
				for _, part := range req.Params.Prompt[1:] {
					if part.Type == "image" && part.Data != "" {
						text += " " + part.MimeType
					}
				}
			}
			if text == "exit" {
				os.Exit(7)
			}
			if text == "forbidden" {
				_ = os.WriteFile("prompted", nil, 0600)
			}
			update(object{"sessionUpdate": "tool_call", "toolCallId": "t", "kind": "read", "title": "private filename", "rawInput": object{"path": "secret"}})
			update(object{"sessionUpdate": "tool_call_update", "toolCallId": "t", "status": "completed"})
			for _, part := range []string{model + "/", previous + "/" + text} {
				update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": part}})
			}
			previous = text
			if text == "hold" {
				pending = req.ID
				continue
			}
			reply(req.ID, object{"stopReason": "end_turn"})
		case "session/cancel":
			_ = os.WriteFile("cancelled", nil, 0600)
			if pending != nil {
				reply(pending, object{"stopReason": "cancelled"})
			}
		}
	}
}

func testCrew(t *testing.T) (*crew, string) {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{dir: t.TempDir(), command: []string{exe, "-test.run=^TestPeer$", "--", "crew-test-peer"}}
	c := newCrew(2, cfg)
	t.Cleanup(c.shutdown)
	return c, cfg.dir
}

func spawn(t *testing.T, c *crew, model, msg string) string {
	t.Helper()
	s, err := c.spawn(spawnInput{Model: model, Prompt: msg})
	if err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func waitOne(t *testing.T, c *crew, ids ...string) Snapshot {
	t.Helper()
	r, err := c.wait(t.Context(), ids, false, 10*time.Second)
	if err != nil || r.TimedOut || len(r.Agents) != 1 {
		t.Fatalf("wait: %+v, %v", r, err)
	}
	return r.Agents[0]
}

func TestParallelTurns(t *testing.T) {
	c, dir := testCrew(t)
	slow := spawn(t, c, "", "hold")
	fast := spawn(t, c, "big", "first")
	if _, err := c.spawn(spawnInput{Prompt: "extra"}); err == nil {
		t.Fatal("limit not enforced")
	}
	s := waitOne(t, c, slow, fast)
	if s.ID != fast || s.State != completed || s.Model != "big" || s.Answer != "big//first" || s.ToolCalls != 1 || s.LastTool != "read" {
		t.Fatalf("%+v", s)
	}
	if _, err := c.send(slow, message{text: "busy"}); err == nil {
		t.Fatal("overlapping turns")
	}
	if _, err := c.send(fast, message{text: "next"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.stop(fast, 1, true); err == nil {
		t.Fatal("stale close")
	}
	s = waitOne(t, c, fast)
	if s.Answer != "big/first/next" || s.Turn != 2 || s.ToolCalls != 1 {
		t.Fatalf("follow-up: %+v", s)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		r, err := c.wait(t.Context(), []string{slow, fast}, true, 0)
		if err != nil || !r.TimedOut || len(r.Agents) != 2 {
			t.Fatalf("snapshot: %+v %v", r, err)
		}
		if r.Agents[0].Answer == "small//hold" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing draft: %+v", r)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := c.stop(slow, 1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/cancelled"); err != nil {
		t.Fatal("agent did not receive session/cancel", err)
	}
	s = waitOne(t, c, slow)
	if s.State != cancelled || s.Answer != "small//hold" {
		t.Fatalf("cancel: %+v", s)
	}
	if _, err := c.stop(slow, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := c.list(); len(got) != 1 || got[0].Answer != "" || got[0].ID != fast {
		t.Fatalf("list: %+v", got)
	}
}

func TestRejectUnconfirmedModel(t *testing.T) {
	c, dir := testCrew(t)
	for _, model := range []string{"unknown", "ignored"} {
		s := waitOne(t, c, spawn(t, c, model, "forbidden"))
		if s.State != failed || !strings.Contains(s.Error, "model") {
			t.Fatalf("%+v", s)
		}
	}
	if _, err := os.Stat(dir + "/prompted"); !os.IsNotExist(err) {
		t.Fatal("prompt delivered to wrong model")
	}
}

func TestDisconnectedAgent(t *testing.T) {
	c, _ := testCrew(t)
	s := waitOne(t, c, spawn(t, c, "", "exit"))
	if s.State != failed || s.Error == "" {
		t.Fatalf("exit: %+v", s)
	}
}

func TestPermissionAndAnswerLimit(t *testing.T) {
	w := &worker{ctx: context.Background(), crew: newCrew(1, config{}), view: Snapshot{State: running}}
	a := agent{w: w}
	req := acp.RequestPermissionRequest{Options: []acp.PermissionOption{
		{OptionId: "always", Kind: "allow_always"}, {OptionId: "once", Kind: "allow_once"},
	}}
	r, err := a.RequestPermission(t.Context(), req)
	if err != nil || r.Outcome.Cancelled == nil || w.view.Denied != 1 {
		t.Fatal("expected denial")
	}
	a.allowOnce = true
	r, err = a.RequestPermission(t.Context(), req)
	if err != nil || r.Outcome.Selected == nil || r.Outcome.Selected.OptionId != "once" {
		t.Fatal("expected allow_once")
	}
	w.update(strings.Repeat("x", maxAnswer-1)+"界", "", "", false)
	w.update("z", "", "", false)
	if !w.view.Truncated || w.answer.Len() != maxAnswer-1 || !utf8.ValidString(w.answer.String()) {
		t.Fatal("invalid truncation")
	}
}
