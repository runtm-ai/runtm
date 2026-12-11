package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// runMcpCreate executes `mcp create <argv>` and returns the body it POSTed.
func runMcpCreate(t *testing.T, argv ...string) (map[string]any, error) {
	t.Helper()
	var body map[string]any
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewMcpCommand(rt)
	cmd.SetArgs(append([]string{"create"}, argv...))
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return body, cmd.Execute()
}

func TestMcpCreateFromJustAURL(t *testing.T) {
	body, err := runMcpCreate(t, "https://mcp.linear.app/sse", "--header", "Authorization=Bearer x")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body["name"] != "linear" || body["display_name"] != "Linear" {
		t.Errorf("name/display_name = %v/%v, want linear/Linear", body["name"], body["display_name"])
	}
	content := body["content"].(map[string]any)
	if content["transport"] != "sse" || content["url"] != "https://mcp.linear.app/sse" {
		t.Errorf("content = %v", content)
	}
	if content["headers"].(map[string]any)["Authorization"] != "Bearer x" {
		t.Errorf("headers = %v", content["headers"])
	}
}

func TestMcpCreateFromACommandAfterDash(t *testing.T) {
	body, err := runMcpCreate(t, "--env", "TOKEN=abc", "--",
		"npx", "-y", "@modelcontextprotocol/server-filesystem", "/workspace")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body["name"] != "filesystem" {
		t.Errorf("name = %v, want filesystem", body["name"])
	}
	content := body["content"].(map[string]any)
	wantArgs := []any{"-y", "@modelcontextprotocol/server-filesystem", "/workspace"}
	if content["transport"] != "stdio" || content["command"] != "npx" || !reflect.DeepEqual(content["args"], wantArgs) {
		t.Errorf("content = %v", content)
	}
}

func TestMcpCreateUrlFlagNoLongerNeedsTransport(t *testing.T) {
	body, err := runMcpCreate(t, "--name", "remote", "--url", "https://mcp.example.com/mcp")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body["content"].(map[string]any)["transport"] != "http" {
		t.Errorf("content = %v, want http", body["content"])
	}
	if _, ok := body["display_name"]; ok {
		t.Errorf("an explicit --name must not invent a display name: %v", body)
	}
}

func TestMcpCreateExplicitFlagsUnchanged(t *testing.T) {
	body, err := runMcpCreate(t, "--name", "files", "--transport", "stdio",
		"--command", "npx", "--arg", "-y", "--arg", "@scope/server")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if body["name"] != "files" || body["content"].(map[string]any)["command"] != "npx" {
		t.Errorf("body = %v", body)
	}
}

func TestMcpCreateRejectsAmbiguousInput(t *testing.T) {
	for _, argv := range [][]string{
		{"not-a-url"},
		{"https://a.example.com", "--url", "https://b.example.com"},
		{"--content", `{"transport":"stdio","command":"x"}`},
	} {
		if _, err := runMcpCreate(t, argv...); err == nil {
			t.Errorf("%v: want an error", argv)
		}
	}
}

func TestMcpNames(t *testing.T) {
	urls := map[string]string{
		"https://mcp.linear.app/mcp":        "linear",
		"https://api.githubcopilot.com/mcp": "githubcopilot",
		"http://localhost:3000/mcp":         "localhost",
	}
	for in, want := range urls {
		if got := mcpNameFromURL(in); got != want {
			t.Errorf("mcpNameFromURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := mcpNameFromCommand("uvx", []string{"mcp-server-git@latest"}); got != "git" {
		t.Errorf("uvx mcp-server-git@latest -> %q, want git", got)
	}
	if got := mcpNameFromCommand("docker", []string{"run", "-i", "ghcr.io/github/github-mcp-server"}); got != "github" {
		t.Errorf("docker run github-mcp-server -> %q, want github", got)
	}
	if got := mcpTitle("google-drive"); !strings.EqualFold(got, "Google Drive") {
		t.Errorf("mcpTitle = %q", got)
	}
}
