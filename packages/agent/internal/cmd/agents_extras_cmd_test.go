package cmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// recorded is one request a fake backend saw.
type cliCall struct {
	method string
	path   string
	query  string
	body   map[string]any
}

// recordingRuntime answers every request with reply and keeps what it saw.
func bRecorder(t *testing.T, reply string) (*Runtime, *[]cliCall) {
	t.Helper()
	var seen []cliCall
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		rec := cliCall{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery}
		_ = json.NewDecoder(r.Body).Decode(&rec.body)
		seen = append(seen, rec)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/me" || strings.HasSuffix(r.URL.Path, "/v1/me") {
			_, _ = w.Write([]byte(`{"organization_id":"org-1"}`))
			return
		}
		_, _ = w.Write([]byte(reply))
	})
	return rt, &seen
}

// last is the last request that wasn't the key's org lookup.
func bLast(t *testing.T, seen *[]cliCall) cliCall {
	t.Helper()
	for i := len(*seen) - 1; i >= 0; i-- {
		if !strings.HasSuffix((*seen)[i].path, "/v1/me") {
			return (*seen)[i]
		}
	}
	t.Fatal("no request reached the backend")
	return cliCall{}
}

func bRun(t *testing.T, cmd interface {
	SetArgs([]string)
	Execute() error
}, args ...string) error {
	t.Helper()
	cmd.SetArgs(args)
	return cmd.Execute()
}

func TestAgentsExtrasRegistered(t *testing.T) {
	agents := NewAgentsCommand(newTestRuntime())
	for _, name := range []string{"runtime", "overview", "grades", "tools", "mcp-servers", "test-run", "disable", "enable"} {
		if !hasSub(agents, name) {
			t.Errorf("agents is missing %q", name)
		}
	}
	mcp := findSub(t, agents, "mcp-servers")
	for _, name := range []string{"attach", "detach"} {
		if !hasSub(mcp, name) {
			t.Errorf("agents mcp-servers is missing %q", name)
		}
	}
}

func TestAgentsCreateSendsRunFlags(t *testing.T) {
	rt, seen := bRecorder(t, `{"id":"a-1","personal":true,"max_run_minutes":180,"proactive":true}`)
	cmd := NewAgentsCommand(rt)
	if err := bRun(t, cmd, "create", "--name", "Scout",
		"--personal", "--max-run-minutes", "180", "--model", "opus",
		"--proactive", "--checkin-cron", "0 9 * * *",
		"--callable-by", `{"humans":false}`, "--owner-team", "team-1",
		"--computer", `{"repo":"acme/ops"}`); err != nil {
		t.Fatalf("create: %v", err)
	}
	got := bLast(t, seen)
	if got.method != http.MethodPost || !strings.HasSuffix(got.path, "/v1/agents") {
		t.Fatalf("request = %s %s", got.method, got.path)
	}
	want := map[string]any{
		"name": "Scout", "personal": true, "max_run_minutes": float64(180), "default_model": "opus",
		"proactive": true, "checkin_cron": "0 9 * * *", "owner_team_id": "team-1",
	}
	for k, v := range want {
		if got.body[k] != v {
			t.Errorf("%s = %v, want %v", k, got.body[k], v)
		}
	}
	if cb, _ := got.body["callable_by"].(map[string]any); cb["humans"] != false {
		t.Errorf("callable_by = %v", got.body["callable_by"])
	}
	if comp, _ := got.body["computer"].(map[string]any); comp["repo"] != "acme/ops" {
		t.Errorf("computer = %v", got.body["computer"])
	}
}

func TestAgentsUpdateRosterModelAndClears(t *testing.T) {
	rt, seen := bRecorder(t, `{"id":"a-1","personal":false}`)
	if err := bRun(t, NewAgentsCommand(rt), "update", "a-1", "--model", "opus", "--personal=false"); err != nil {
		t.Fatalf("update: %v", err)
	}
	got := bLast(t, seen)
	if got.method != http.MethodPatch || got.body["default_model"] != "opus" || got.body["personal"] != false {
		t.Errorf("request = %s %v", got.method, got.body)
	}

	rt, seen = bRecorder(t, `{"id":"a-1"}`)
	if err := bRun(t, NewAgentsCommand(rt), "update", "a-1", "--clear-model"); err != nil {
		t.Fatalf("update --clear-model: %v", err)
	}
	if v, ok := bLast(t, seen).body["default_model"]; !ok || v != nil {
		t.Errorf("default_model = %v (present %v), want explicit null", v, ok)
	}
}

func TestAgentsUpdateTriggerModelStillGoesToConfig(t *testing.T) {
	rt, seen := bRecorder(t, `{"id":"s-1"}`)
	if err := bRun(t, NewAgentsCommand(rt), "update", "s-1", "--type", "slack", "--model", "opus"); err != nil {
		t.Fatalf("update --type slack: %v", err)
	}
	got := bLast(t, seen)
	config, _ := got.body["config"].(map[string]any)
	if config["default_model"] != "opus" {
		t.Errorf("config = %v, want default_model opus", got.body["config"])
	}
	if _, leaked := got.body["default_model"]; leaked {
		t.Error("a trigger update must not send a top-level default_model")
	}
}

func TestAgentsRejectsBadRunFlags(t *testing.T) {
	cases := map[string][]string{
		"too short":               {"update", "a-1", "--max-run-minutes", "4"},
		"too long":                {"update", "a-1", "--max-run-minutes", "4321"},
		"model and clear":         {"update", "a-1", "--model", "opus", "--clear-model"},
		"personal on a trigger":   {"update", "s-1", "--type", "slack", "--personal"},
		"computer with template":  {"create", "--name", "X", "--computer", "{}", "--template", "t"},
		"model on trigger create": {"create", "--type", "slack", "--name", "X", "--model", "opus"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			rt, seen := bRecorder(t, `{}`)
			cmd := NewAgentsCommand(rt)
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			if err := bRun(t, cmd, args...); err == nil {
				t.Error("expected an error")
			}
			for _, r := range *seen {
				if !strings.HasSuffix(r.path, "/v1/me") {
					t.Errorf("nothing should be sent, got %s %s", r.method, r.path)
				}
			}
		})
	}
}

func TestAgentsExtrasRoutes(t *testing.T) {
	cases := []struct {
		args   []string
		method string
		suffix string
		body   map[string]any
	}{
		{[]string{"runtime"}, http.MethodGet, "/v1/agents/runtime", nil},
		{[]string{"overview", "a-1"}, http.MethodGet, "/v1/agents/a-1/overview", nil},
		{[]string{"tools", "a-1"}, http.MethodGet, "/v1/agents/a-1/tools", nil},
		{[]string{"grades", "a-1"}, http.MethodGet, "/v1/agents/a-1/grades", nil},
		{[]string{"mcp-servers", "a-1"}, http.MethodGet, "/v1/agents/a-1/mcp-servers", nil},
		{[]string{"mcp-servers", "attach", "a-1", "m-1"}, http.MethodPatch, "/v1/agents/a-1/mcp-servers/m-1", map[string]any{"on_computer": true}},
		{[]string{"mcp-servers", "detach", "a-1", "m-1"}, http.MethodPatch, "/v1/agents/a-1/mcp-servers/m-1", map[string]any{"on_computer": false}},
		{[]string{"test-run", "a-1", "hello"}, http.MethodPost, "/v1/agents/a-1/runs", map[string]any{"prompt": "hello"}},
		{[]string{"disable", "a-1"}, http.MethodPost, "/v1/agents/a-1/disable", nil},
		{[]string{"enable", "a-1"}, http.MethodPost, "/v1/agents/a-1/enable", nil},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			rt, seen := bRecorder(t, `{}`)
			if err := bRun(t, NewAgentsCommand(rt), tc.args...); err != nil {
				t.Fatalf("%v", err)
			}
			got := bLast(t, seen)
			if got.method != tc.method || !strings.HasSuffix(got.path, tc.suffix) {
				t.Errorf("request = %s %s, want %s …%s", got.method, got.path, tc.method, tc.suffix)
			}
			for k, v := range tc.body {
				if got.body[k] != v {
					t.Errorf("%s = %v, want %v", k, got.body[k], v)
				}
			}
		})
	}
}

func TestAgentsGradesPaging(t *testing.T) {
	rt, seen := bRecorder(t, `{}`)
	if err := bRun(t, NewAgentsCommand(rt), "grades", "a-1", "--page-size", "5", "--page-token", "tok"); err != nil {
		t.Fatal(err)
	}
	if q := bLast(t, seen).query; !strings.Contains(q, "page_size=5") || !strings.Contains(q, "page_token=tok") {
		t.Errorf("query = %q", q)
	}
}
