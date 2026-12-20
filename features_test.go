package main

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSessionOptionsAndHistory(t *testing.T) {
	c, dir := testCrew(t)
	c.cfg.Servers = map[string]endpoint{"review": {URL: "http://localhost:1234/mcp"}, "edit": {Command: os.Args[0]}}
	d, err := c.cfg.discover(t.Context(), "big")
	if err != nil || d.ModeStatus != "available" || d.EffortStatus != "available" || !d.Resume || !d.Fork || !d.History || !d.Images || !slices.Equal(d.Servers, []string{"edit", "review"}) || !slices.Contains(d.Efforts, "high") {
		t.Fatalf("%+v %v", d, err)
	}
	f, err := os.Create(filepath.Join(dir, "sample.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	run := func(in spawnInput) Snapshot {
		t.Helper()
		s, err := c.spawn(in)
		if err != nil {
			t.Fatal(err)
		}
		return waitOne(t, c, s.ID)
	}
	base := run(spawnInput{Prompt: "inspect", Mode: "plan", Model: "big", Effort: "high", Servers: []string{"review"}, Images: []string{"sample.png"}})
	if base.State != completed || base.Answer != "big//s review image/png" || base.Mode != "plan" || base.Effort != "high" || base.SessionID != "s" {
		t.Fatalf("%+v", base)
	}
	if _, err := c.spawn(spawnInput{Prompt: "wrong", Resume: "s"}); err == nil {
		t.Fatal("concurrent resume")
	}
	if _, err := c.stop(base.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	fork := run(spawnInput{Prompt: "inspect", Fork: "s", Servers: []string{"edit"}})
	if fork.SessionID != "branch" || fork.Answer != "small/memory/branch edit" {
		t.Fatalf("%+v", fork)
	}
	original := run(spawnInput{Prompt: "inspect", Resume: "s"})
	if original.SessionID != "s" || original.Answer != "small/memory/s " {
		t.Fatalf("%+v", original)
	}
}

func TestRejectUnsupportedSelections(t *testing.T) {
	c, dir := testCrew(t)
	for _, in := range []spawnInput{{Effort: "high"}, {Resume: "outside"}, {Mode: "ghost"}, {Images: []string{"../x.png"}}} {
		in.Prompt = "forbidden"
		w, err := c.spawn(in)
		if err != nil {
			t.Fatal(err)
		}
		if r := waitOne(t, c, w.ID); r.State != failed {
			t.Fatalf("expected error %+v", r)
		}
		if _, err := c.stop(w.ID, 1, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dir + "/prompted"); !os.IsNotExist(err) {
		t.Fatal("unexpected prompt")
	}
	for _, in := range []spawnInput{{Servers: []string{"unknown"}}, {Fork: "s", Resume: "s"}} {
		in.Prompt = "forbidden"
		if _, err := c.spawn(in); err == nil {
			t.Fatal("invalid selection accepted")
		}
	}
}

func TestConfigAndMinimalSchema(t *testing.T) {
	c, dir := testCrew(t)
	configFile := filepath.Join(dir, "config.json")
	parse := func(raw string) (settings, error) {
		t.Helper()
		if err := os.WriteFile(configFile, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		return readSettings(configFile)
	}
	for _, bad := range []string{`{"features":["bad"]}`, `{"unknown":true}`, `{"mcp_servers":{"a":{"command":"relative"}}}`, `{"mcp_servers":{"a":{"url":"file:///tmp/x"}}}`} {
		if _, err := parse(bad); err == nil {
			t.Fatalf("bad config accepted %s", bad)
		}
	}
	cfg, err := parse(`{"features":[],"mcp_servers":{"edit":{"url":"https://example.com/mcp"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.settings = cfg
	d, err := c.cfg.discover(t.Context(), "")
	if err != nil || d.ModeStatus != "disabled" || d.EffortStatus != "disabled" {
		t.Fatalf("%+v %v", d, err)
	}
	ctx := t.Context()
	a, b := mcp.NewInMemoryTransports()
	srv, err := server(c).Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	list, err := client.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 6 {
		t.Fatal(err, list)
	}
	for _, tool := range list.Tools {
		data, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for field := range featureFields {
			if strings.Contains(string(data), `"`+field+`"`) {
				t.Fatalf("exposed %q in %s", field, data)
			}
		}
	}
	res, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "agent_spawn", Arguments: object{"images": []string{"x"}, "prompt": "no"}})
	if err != nil || !res.IsError || len(c.list()) != 0 {
		t.Fatalf("disabled field accepted: %+v %v", res, err)
	}
}

func TestImageBoundaries(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/fake.png", []byte("plain text"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/large.jpg", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(dir+"/large.jpg", maxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"fake.png", "large.jpg", "../x", dir, "."} {
		if _, err := (message{images: []string{path}}).blocks(dir, true); err == nil {
			t.Fatal(path)
		}
	}
	if _, err := (message{images: []string{"x"}}).blocks(dir, false); err == nil {
		t.Fatal("images unsupported")
	}
}
