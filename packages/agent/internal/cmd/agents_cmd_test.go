package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentListHasAllFlag(t *testing.T) {
	list := findSub(t, NewAgentsCommand(newTestRuntime()), "list")
	if list.Flags().Lookup("all") == nil {
		t.Fatal("agents list should have an --all flag")
	}
}

func TestListAllAgentsKeysEachSourceAndReportsErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/cloud") {
		case "/v1/agents":
			fmt.Fprint(w, `[{"id":"a1","name":"Pepper"}]`)
		case "/v1/slack/integrations":
			fmt.Fprint(w, `[{"id":"s1","name":"Runtime","config":{"default_model":"sonnet"}}]`)
		case "/v1/email/integrations":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"detail":"Missing required scope: integrations:read"}`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()

	raw, err := json.Marshal(listAllAgents(newTestClient(srv.URL)))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"roster", "slack", "github", "linear"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing %q in %s", key, raw)
		}
	}
	if _, ok := got["email"]; ok {
		t.Errorf("email failed and should not be listed: %s", raw)
	}
	errs, _ := got["errors"].(map[string]any)
	email, _ := errs["email"].(map[string]any)
	if email["status"] != float64(403) {
		t.Errorf("errors.email = %v, want status 403", errs["email"])
	}
	if !strings.Contains(string(raw), `"default_model":"sonnet"`) {
		t.Errorf("slack config should pass through: %s", raw)
	}
}

func TestAgentsUpdateAccessGrant(t *testing.T) {
	var method, path string
	var body map[string]any
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewAgentsCommand(rt)
	cmd.SetArgs([]string{"update", "ag-1", "--access-grant", `{"allowed_templates":["gtm-machine"]}`})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if method != http.MethodPatch || !strings.HasSuffix(path, "/v1/agents/ag-1") {
		t.Errorf("%s %s, want PATCH of the roster agent", method, path)
	}
	grant, _ := body["access_grant"].(map[string]any)
	if fmt.Sprint(grant["allowed_templates"]) != "[gtm-machine]" {
		t.Errorf("body = %v, want the grant sent as given", body)
	}
}

// --- proactive and memory ---------------------------------------------------

// agentsUpdate runs `agents update <argv>` against a fake API and returns the
// requests made ("METHOD path"), the PATCH body, and the command's error.
func agentsUpdate(t *testing.T, argv ...string) (calls []string, body map[string]any, err error) {
	return agentsUpdateOn(t, true, argv...)
}

// agentsUpdateOn runs `agents update` against a server that knows the Proactive
// fields (it answers with the agent, those fields included) or one from before
// them (it ignores them and answers without).
func agentsUpdateOn(t *testing.T, knowsProactive bool, argv ...string) (calls []string, body map[string]any, err error) {
	t.Helper()
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/cloud"))
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		answer := map[string]any{"id": "ag-1", "name": "Nebula"}
		if knowsProactive {
			answer["proactive"], answer["memory"] = body["proactive"], body["memory"]
		}
		_ = json.NewEncoder(w).Encode(answer)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewAgentsCommand(rt)
	cmd.SetArgs(append([]string{"update"}, argv...))
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err = cmd.Execute()
	return calls, body, err
}

// memoryFile writes content to a temp file and returns its path.
func memoryFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "MEMORY.md")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestAgentsUpdateProactiveAndMemory(t *testing.T) {
	memory := "## Pinned\n- Ana prefers email, not Slack.\n\n## Open promises\n"
	atLimit := strings.Repeat("m", maxAgentMemoryBytes)
	cases := []struct {
		name string
		argv []string
		want map[string]any
	}{
		{"--memory-file sends the file's content", []string{"--memory-file", memoryFile(t, memory)}, map[string]any{"memory": memory}},
		{"a file of exactly the limit is sent", []string{"--memory-file", memoryFile(t, atLimit)}, map[string]any{"memory": atLimit}},
		{"--clear-memory sends an empty string", []string{"--clear-memory"}, map[string]any{"memory": ""}},
		{"--proactive", []string{"--proactive"}, map[string]any{"proactive": true}},
		{"--no-proactive", []string{"--no-proactive"}, map[string]any{"proactive": false}},
		{"--proactive=false", []string{"--proactive=false"}, map[string]any{"proactive": false}},
		{"together with other roster fields", []string{"--proactive", "--memory-file", memoryFile(t, memory), "--description", "Chases invoices"},
			map[string]any{"proactive": true, "memory": memory, "description": "Chases invoices"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls, body, err := agentsUpdate(t, append([]string{"ag-1"}, tc.argv...)...)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if fmt.Sprint(calls) != "[PATCH /v1/agents/ag-1]" {
				t.Errorf("calls = %v, want one PATCH of the roster agent", calls)
			}
			if fmt.Sprint(body) != fmt.Sprint(tc.want) {
				t.Errorf("body = %v\nwant   %v", body, tc.want)
			}
		})
	}
}

// Every sandbox updates this CLI on its own, so it can be newer than the server.
// A server from before Proactive ignores these fields and answers 200: the
// command must not report a switch or a memory that was never saved.
func TestAnOlderServerThatIgnoredProactiveOrMemoryIsNotReportedAsSaved(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want string
	}{
		{"--proactive", []string{"--proactive"}, "--proactive"},
		{"--no-proactive", []string{"--no-proactive"}, "--proactive"},
		{"--memory-file", []string{"--memory-file", memoryFile(t, "## Pinned\n")}, "--memory-file"},
		{"--clear-memory", []string{"--clear-memory"}, "--memory-file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := agentsUpdateOn(t, false, append([]string{"ag-1"}, tc.argv...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "older than this CLI") {
				t.Fatalf("err = %v, want one naming %s and an older server", err, tc.want)
			}
		})
	}
	// Fields the older server knows are saved as before.
	if _, _, err := agentsUpdateOn(t, false, "ag-1", "--description", "Chases invoices"); err != nil {
		t.Fatalf("a field the server knows: %v", err)
	}
}

func TestAgentsUpdateProactiveAndMemoryRefusals(t *testing.T) {
	// One byte over; the é makes it fewer characters than bytes, and the
	// limit is in bytes.
	oversized := strings.Repeat("é", maxAgentMemoryBytes/2) + "x"
	cases := []struct {
		name string
		argv []string
		want string
	}{
		// RUN-622: the API's cap went from 8192 to 16384 characters (about 4,000 tokens).
		{"an oversized file", []string{"--memory-file", memoryFile(t, oversized)}, "16384 bytes"},
		{"a missing file", []string{"--memory-file", filepath.Join(t.TempDir(), "nope.md")}, "--memory-file"},
		{"a file that is not text", []string{"--memory-file", memoryFile(t, "\xff\xfe\x00binary")}, "UTF-8"},
		{"--memory-file with --clear-memory", []string{"--memory-file", memoryFile(t, "m"), "--clear-memory"}, "mutually exclusive"},
		{"--proactive with --no-proactive", []string{"--proactive", "--no-proactive"}, "mutually exclusive"},
		{"--proactive on a trigger", []string{"--type", "slack", "--proactive"}, "roster"},
		{"--memory-file on a trigger", []string{"--type", "slack", "--memory-file", memoryFile(t, "m")}, "roster"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls, _, err := agentsUpdate(t, append([]string{"ag-1"}, tc.argv...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one naming %q", err, tc.want)
			}
			if len(calls) != 0 {
				t.Errorf("calls = %v, want none", calls)
			}
		})
	}
}

func TestAccessGrantIsRosterOnly(t *testing.T) {
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewAgentsCommand(rt)
	cmd.SetArgs([]string{"update", "s-1", "--type", "slack", "--access-grant", `{}`})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "roster") {
		t.Errorf("err = %v, want a roster-only error", err)
	}
}
