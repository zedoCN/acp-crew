package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCP(t *testing.T) {
	c, _ := testCrew(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a, b := mcp.NewInMemoryTransports()
	srv, err := server(c).Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args object, wantError bool) string {
		t.Helper()
		r, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "agent_" + name, Arguments: args})
		if err != nil || r.IsError != wantError {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		data, err := json.Marshal(r.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if r := call("discover", object{"model": "big"}, false); !strings.Contains(r, `"high"`) {
		t.Fatal(r)
	}
	if r := call("history", object{"cursor": "2"}, false); !strings.Contains(r, `"session_id":"s"`) {
		t.Fatal(r)
	}
	call("spawn", object{"prompt": " "}, true)
	call("spawn", object{"prompt": "hello", "command": "other"}, true)
	first := call("spawn", object{"prompt": "hello"}, false)
	if !strings.Contains(first, `"id":"a1"`) {
		t.Fatal(first)
	}
	ids := []string{"a1"}
	call("wait", object{"ids": ids, "timeout_ms": 60001}, true)
	call("wait", object{"ids": []string{"a1", "a1"}}, true)
	r := call("wait", object{"ids": ids}, false)
	if !strings.Contains(r, `"answer":"small//hello"`) || strings.Contains(r, "private") || strings.Contains(r, "secret") {
		t.Fatal(r)
	}
	if r = call("list", object{}, false); strings.Contains(r, "hello") {
		t.Fatal(r)
	}
	call("send", object{"id": "a1", "prompt": "hold"}, false)
	call("cancel", object{"id": "a1", "turn": 1}, true)
	call("cancel", object{"id": "a1", "turn": 2}, false)
	if r := call("close", object{"id": "a1", "turn": 2}, false); !strings.Contains(r, `"closed":true`) {
		t.Fatal(r)
	}
	if r = call("list", object{}, false); !strings.Contains(r, `"agents":[]`) {
		t.Fatal(r)
	}
}

func TestShutdownDuringStart(t *testing.T) {
	c, _ := testCrew(t)
	spawn(t, c, "", "hold")
	c.shutdown()
	if got := c.list()[0].State; got != cancelled {
		t.Fatal(got)
	}
	if _, err := c.spawn(spawnInput{Prompt: "another"}); err == nil {
		t.Fatal("spawn succeeded after shutdown")
	}
}
