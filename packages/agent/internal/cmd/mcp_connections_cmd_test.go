package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// recordedRequest is one call the fake backend saw.
type recordedRequest struct {
	Method string
	Path   string
	Body   map[string]any
}

// runCmd executes argv against root (built from rt) with a fake backend that
// answers every request with reply, and returns what it saw plus stdout.
func runCmd(t *testing.T, build func(*Runtime) *cobra.Command, reply string, argv ...string) ([]recordedRequest, string, error) {
	t.Helper()
	var seen []recordedRequest
	rt, stdout := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		req := recordedRequest{Method: r.Method, Path: r.URL.Path}
		_ = json.NewDecoder(r.Body).Decode(&req.Body)
		seen = append(seen, req)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, reply)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := build(rt)
	cmd.SetArgs(argv)
	err := cmd.Execute()
	return seen, stdout.String(), err
}

func mcpCmd(rt *Runtime) *cobra.Command {
	c := NewMcpCommand(rt)
	c.SilenceUsage, c.SilenceErrors = true, true
	return c
}

func toolsCmd(rt *Runtime) *cobra.Command {
	c := NewToolsCommand(rt)
	c.SilenceUsage, c.SilenceErrors = true, true
	return c
}

func TestMcpConnectionsRegistered(t *testing.T) {
	mcp := NewMcpCommand(newTestRuntime())
	for _, name := range []string{"connections", "oauth-app"} {
		if !hasSub(mcp, name) {
			t.Errorf("mcp is missing %q", name)
		}
	}
	conns := findSub(t, mcp, "connections")
	for _, name := range []string{"list", "get", "create", "update", "delete", "oauth", "detect-auth"} {
		if !hasSub(conns, name) {
			t.Errorf("mcp connections is missing %q", name)
		}
	}
	if !hasSub(NewToolsCommand(newTestRuntime()), "personal-policy") {
		t.Error("tools is missing personal-policy")
	}
}

func TestMcpConnectionsCreateDefaultsToPersonalToken(t *testing.T) {
	seen, _, err := runCmd(t, mcpCmd, `{}`, "connections", "create", "srv1", "--token", "tok")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := seen[len(seen)-1]
	if got.Method != http.MethodPost || !strings.HasSuffix(got.Path, "/agent-directives/srv1/connections") {
		t.Fatalf("request = %s %s", got.Method, got.Path)
	}
	want := map[string]any{
		"auth_kind": "api_token", "auth_method": "api_token", "scope": "personal",
		"credentials": map[string]any{"token": "tok"},
	}
	if !reflect.DeepEqual(got.Body, want) {
		t.Errorf("body = %v, want %v", got.Body, want)
	}
}

func TestMcpConnectionsCreateAgentScopeHeaders(t *testing.T) {
	seen, _, err := runCmd(t, mcpCmd, `{}`, "connections", "create", "srv1",
		"--scope", "agent", "--agent-id", "ag1", "--header", "X-Api-Key=abc")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	body := seen[len(seen)-1].Body
	if body["auth_kind"] != "headers" || body["scope"] != "agent" || body["agent_id"] != "ag1" {
		t.Errorf("body = %v", body)
	}
}

func TestMcpConnectionsCreateRejectsBadInput(t *testing.T) {
	for _, argv := range [][]string{
		{"connections", "create", "srv1"},
		{"connections", "create", "srv1", "--token", "a", "--env", "K=v"},
		{"connections", "create", "srv1", "--token", "a", "--scope", "agent"},
		{"connections", "create", "srv1", "--token", "a", "--agent-id", "ag1"},
		{"connections", "create", "srv1", "--token", "a", "--scope", "team"},
	} {
		if _, _, err := runCmd(t, mcpCmd, `{}`, argv...); err == nil {
			t.Errorf("%v: want an error", argv)
		}
	}
}

func TestMcpConnectionsOAuthBeginsPersonalFlow(t *testing.T) {
	seen, out, err := runCmd(t, mcpCmd, `{"install_url":"https://idp/authorize","state":"s"}`,
		"connections", "oauth", "srv1")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := seen[len(seen)-1]
	if !strings.HasSuffix(got.Path, "/agent-directives/srv1/connections:begin-oauth") {
		t.Errorf("path = %s", got.Path)
	}
	if got.Body["auth_method"] != "oauth" || got.Body["scope"] != "personal" {
		t.Errorf("body = %v", got.Body)
	}
	if !strings.Contains(out, "https://idp/authorize") {
		t.Errorf("stdout lacks install_url: %s", out)
	}
}

func TestMcpConnectionsListFiltersByScope(t *testing.T) {
	reply := `{"connections":[{"id":"p","user_id":"u1"},{"id":"a","agent_id":"ag1"},{"id":"o"}]}`
	for scope, want := range map[string]string{"personal": "p", "agent": "a", "org": "o"} {
		seen, out, err := runCmd(t, mcpCmd, reply, "connections", "list", "--scope", scope)
		if err != nil {
			t.Fatalf("%s: execute: %v", scope, err)
		}
		if !strings.HasSuffix(seen[len(seen)-1].Path, "/agent-directives/connections") {
			t.Errorf("%s: path = %s", scope, seen[len(seen)-1].Path)
		}
		var body struct {
			Connections []struct{ ID string } `json:"connections"`
		}
		if err := json.Unmarshal([]byte(out), &body); err != nil {
			t.Fatalf("%s: decode %q: %v", scope, out, err)
		}
		if len(body.Connections) != 1 || body.Connections[0].ID != want {
			t.Errorf("%s: got %+v, want only %q", scope, body.Connections, want)
		}
	}
}

func TestMcpConnectionsUpdateSendsOnlyChangedFields(t *testing.T) {
	seen, _, err := runCmd(t, mcpCmd, `{}`, "connections", "update", "srv1", "c1", "--env", "K=v")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := seen[len(seen)-1]
	if got.Method != http.MethodPatch || !strings.HasSuffix(got.Path, "/agent-directives/srv1/connections/c1") {
		t.Fatalf("request = %s %s", got.Method, got.Path)
	}
	want := map[string]any{"credentials": map[string]any{"K": "v"}}
	if !reflect.DeepEqual(got.Body, want) {
		t.Errorf("body = %v, want %v", got.Body, want)
	}
}

func TestMcpOAuthAppSetOkta(t *testing.T) {
	seen, _, err := runCmd(t, mcpCmd, `{}`, "oauth-app", "set", "srv1",
		"--provider", "okta", "--okta-domain", "acme.okta.com", "--client-id", "cid")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	got := seen[len(seen)-1]
	if got.Method != http.MethodPut || !strings.HasSuffix(got.Path, "/agent-directives/srv1/oauth-client") {
		t.Fatalf("request = %s %s", got.Method, got.Path)
	}
	want := map[string]any{"provider": "okta", "okta_domain": "acme.okta.com", "client_id": "cid"}
	if !reflect.DeepEqual(got.Body, want) {
		t.Errorf("body = %v, want %v", got.Body, want)
	}
	if _, _, err := runCmd(t, mcpCmd, `{}`, "oauth-app", "set", "srv1",
		"--provider", "custom", "--client-id", "cid"); err == nil {
		t.Error("custom without --issuer: want an error")
	}
}

func TestPersonalPolicySetEditsLists(t *testing.T) {
	reply := `{"disabled_tools":["snowflake","notion"],"disabled_mcp_servers":[]}`
	seen, _, err := runCmd(t, toolsCmd, reply, "personal-policy", "set",
		"--enable-tool", "notion", "--disable-tool", "bigquery")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(seen) != 2 || seen[0].Method != http.MethodGet || seen[1].Method != http.MethodPatch {
		t.Fatalf("requests = %+v, want GET then PATCH", seen)
	}
	want := map[string]any{"disabled_tools": []any{"snowflake", "bigquery"}}
	if !reflect.DeepEqual(seen[1].Body, want) {
		t.Errorf("body = %v, want %v (mcp list untouched)", seen[1].Body, want)
	}
}

func TestToolsCreateAgentScope(t *testing.T) {
	seen, _, err := runCmd(t, toolsCmd, `{}`, "create", "--provider", "stripe",
		"--auth-method", "api_key", "--credentials", `{"api_key":"rk"}`,
		"--scope", "agent", "--agent-id", "ag1")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	body := seen[len(seen)-1].Body
	if body["scope"] != "agent" || body["agent_id"] != "ag1" {
		t.Errorf("body = %v", body)
	}
	if _, _, err := runCmd(t, toolsCmd, `{}`, "create", "--provider", "stripe",
		"--auth-method", "api_key", "--credentials", `{}`, "--scope", "agent"); err == nil {
		t.Error("--scope agent without --agent-id: want an error")
	}
}
