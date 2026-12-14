package cmd

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionConnectorsRoutes(t *testing.T) {
	cases := []struct {
		args    []string
		method  string
		suffix  string
		enabled any
	}{
		{[]string{"list", "s-1"}, http.MethodGet, "/sessions/s-1/connectors", nil},
		{[]string{"disable", "s-1", "mcp:abc"}, http.MethodPatch, "/sessions/s-1/connectors/mcp:abc", false},
		{[]string{"enable", "s-1", "mcp:abc"}, http.MethodPatch, "/sessions/s-1/connectors/mcp:abc", true},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			rt, seen := bRecorder(t, `{}`)
			if err := bRun(t, newSessionConnectors(rt), tc.args...); err != nil {
				t.Fatal(err)
			}
			got := bLast(t, seen)
			if got.method != tc.method || !strings.HasSuffix(got.path, tc.suffix) {
				t.Errorf("request = %s %s, want %s …%s", got.method, got.path, tc.method, tc.suffix)
			}
			if tc.enabled != nil && got.body["enabled"] != tc.enabled {
				t.Errorf("enabled = %v, want %v", got.body["enabled"], tc.enabled)
			}
		})
	}
}

func TestSessionHarnessRunBody(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "triage")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(skill, []byte("# triage"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt, seen := bRecorder(t, `{"id":"r-1"}`)
	if err := bRun(t, newSessionHarnessRun(rt), "s-1", "classify", "--skill", skill, "--max-tool-calls", "3", "--timeout", "90"); err != nil {
		t.Fatal(err)
	}
	got := bLast(t, seen)
	if got.method != http.MethodPost || !strings.HasSuffix(got.path, "/v0/sessions/s-1/harness-runs") {
		t.Fatalf("request = %s %s", got.method, got.path)
	}
	if got.body["prompt"] != "classify" || got.body["max_tool_calls"] != float64(3) || got.body["timeout_seconds"] != float64(90) {
		t.Errorf("body = %v", got.body)
	}
	skills, _ := got.body["skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("skills = %v", got.body["skills"])
	}
	if s, _ := skills[0].(map[string]any); s["name"] != "triage" || s["content"] != "# triage" {
		t.Errorf("skill = %v", skills[0])
	}
}

func TestSessionHarnessRunRejectsLongTimeout(t *testing.T) {
	rt, seen := bRecorder(t, `{}`)
	cmd := newSessionHarnessRun(rt)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	if err := bRun(t, cmd, "s-1", "x", "--timeout", "301"); err == nil {
		t.Error("a timeout past 300s should error")
	}
	if len(*seen) != 0 {
		t.Error("nothing should be sent")
	}
}

func TestSessionPromptRewindSendsCheckpoint(t *testing.T) {
	rt, seen := bRecorder(t, `{}`)
	if err := bRun(t, newSessionPromptRewind(rt), "s-1", "--checkpoint", "9b1f"); err != nil {
		t.Fatal(err)
	}
	got := bLast(t, seen)
	if got.body["checkpoint_id"] != "9b1f" {
		t.Errorf("body = %v, want checkpoint_id", got.body)
	}
	if _, stale := got.body["to_index"]; stale {
		t.Error("to_index is not a field the API reads")
	}

	cmd := newSessionPromptRewind(rt)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	if err := bRun(t, cmd, "s-1"); err == nil {
		t.Error("rewind without --checkpoint should error")
	}
}

func TestSessionRunServerSendsRealFields(t *testing.T) {
	rt, seen := bRecorder(t, `{}`)
	if err := bRun(t, newSessionRunServer(rt), "s-1", "--project-type", "node", "--working-dir", "/home/user/app", "--port", "5173"); err != nil {
		t.Fatal(err)
	}
	got := bLast(t, seen)
	if got.body["project_type"] != "node" || got.body["working_dir"] != "/home/user/app" || got.body["port"] != float64(5173) {
		t.Errorf("body = %v", got.body)
	}
	if newSessionRunServer(rt).Flags().Lookup("command") != nil {
		t.Error("--command was never read by the API and should be gone")
	}
}

func TestSessionApprovalsInboxAndCount(t *testing.T) {
	rt, seen := bRecorder(t, `[]`)
	approvals := newSessionApprovals(rt)
	if err := bRun(t, approvals, "inbox", "--requested-by-me"); err != nil {
		t.Fatal(err)
	}
	got := bLast(t, seen)
	if !strings.HasSuffix(got.path, "/approvals") || got.query != "view=requested_by_me" {
		t.Errorf("request = %s ?%s", got.path, got.query)
	}
	if err := bRun(t, newSessionApprovals(rt), "count"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(bLast(t, seen).path, "/approvals/count") {
		t.Errorf("path = %s", bLast(t, seen).path)
	}
}

func TestSessionSearchStateAndMode(t *testing.T) {
	rt, seen := bRecorder(t, `{}`)
	if err := bRun(t, newSessionSearch(rt), "--state", "running", "--state", "paused", "--mode", "plan"); err != nil {
		t.Fatal(err)
	}
	q := bLast(t, seen).query
	for _, want := range []string{"state=running", "state=paused", "mode=plan"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q is missing %s", q, want)
		}
	}
}

func TestSessionPromptEffortAndFast(t *testing.T) {
	cmd := newSessionPrompt(newTestRuntime())
	for _, name := range []string{"effort", "fast"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("session prompt is missing --%s", name)
		}
	}
}

func TestHookCommandsOnlyForPreToolUsePrompt(t *testing.T) {
	hooks := findSub(t, NewGuardrailsCommand(newTestRuntime()), "hooks")
	create := findSub(t, hooks, "create")
	if create.Flags().Lookup("commands") == nil {
		t.Fatal("guardrails hooks create is missing --commands")
	}
}
