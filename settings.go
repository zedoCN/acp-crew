package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/jsonschema-go/jsonschema"
)

// Only the operator can register commands and endpoints. They never appear
// in tool schemas, discovery responses or worker snapshots.
type settings struct {
	Features []string            `json:"features"`
	Servers  map[string]endpoint `json:"mcp_servers"`
}

type endpoint struct {
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	URL     string   `json:"url,omitempty"`
}

var featureFields = map[string]string{
	"images": "images", "resume_session": "history", "fork_session": "fork",
	"mode": "mode", "effort": "effort", "mcp_servers": "mcp",
}

func (s settings) enabled(feature string) bool {
	return s.Features == nil || slices.Contains(s.Features, feature)
}

func readSettings(path string) (settings, error) {
	var s settings
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	data = bytes.TrimSpace(data)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) == 0 || data[0] != '{' || dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF {
		return s, errors.New("invalid config: expected a single JSON object with features and/or mcp_servers")
	}
	known := map[string]bool{"discovery": true}
	for _, f := range featureFields {
		known[f] = true
	}
	for _, f := range s.Features {
		if !known[f] {
			return s, fmt.Errorf("unknown feature %q", f)
		}
	}
	namePattern := regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	for name, ep := range s.Servers {
		if !namePattern.MatchString(name) {
			return s, errors.New("invalid MCP server name")
		}
		if ep.URL != "" {
			u, err := url.Parse(ep.URL)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || ep.Command != "" || ep.Args != nil {
				return s, fmt.Errorf("invalid HTTP definition for %q", name)
			}
		} else if !filepath.IsAbs(ep.Command) {
			return s, fmt.Errorf("expected an absolute command for %q", name)
		}
	}
	return s, nil
}

func (s settings) selectServers(names []string) ([]acp.McpServer, error) {
	if len(names) > 0 && !s.enabled("mcp") {
		return nil, errors.New("MCP selection disabled")
	}
	var result []acp.McpServer
	for i, name := range names {
		ep, ok := s.Servers[name]
		if !ok || slices.Contains(names[:i], name) {
			return nil, fmt.Errorf("unknown or duplicate MCP server %q", name)
		}
		if ep.URL != "" {
			result = append(result, acp.McpServer{Http: &acp.McpServerHttpInline{Type: "http", Name: name, Url: ep.URL}})
		} else {
			result = append(result, acp.McpServer{Stdio: &acp.McpServerStdio{Name: name, Command: ep.Command, Args: ep.Args}})
		}
	}
	return result, nil
}

// The MCP SDK validates arguments against this closed schema before dispatch.
func inputSchema[T any](s settings) *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	for field, feature := range featureFields {
		if !s.enabled(feature) || (field == "mcp_servers" && len(s.Servers) == 0) {
			delete(schema.Properties, field)
		}
	}
	return schema
}
