package cmd

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// searchRuntime serves GET /sessions/{id} from `sessions` (id -> JSON body)
// and answers every search with an empty page, recording each request.
func searchRuntime(t *testing.T, sessions map[string]string) (rt *Runtime, calls *[]string, query *url.Values) {
	t.Helper()
	calls, query = &[]string{}, &url.Values{}
	rt, _ = shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/cloud")
		*calls = append(*calls, r.Method+" "+path)
		w.Header().Set("Content-Type", "application/json")
		if path == "/sessions:search" {
			*query = r.URL.Query()
			fmt.Fprint(w, `{"sessions":[],"total":0}`)
			return
		}
		body, ok := sessions[strings.TrimPrefix(path, "/sessions/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"detail":"Session not found"}`)
			return
		}
		fmt.Fprint(w, body)
	})
	return rt, calls, query
}

func TestSessionSearchRosterAgentFlags(t *testing.T) {
	cases := []struct {
		name       string
		sessionEnv string
		argv       []string
		wantAgents []string
		wantOwn    string
		wantCalls  []string
	}{
		{
			name:       "--roster-agent is repeatable and --include-own passes through",
			argv:       []string{"--roster-agent", "ag-1", "--roster-agent", "ag-2", "--team-mode", "--include-own"},
			wantAgents: []string{"ag-1", "ag-2"},
			wantOwn:    "true",
			wantCalls:  []string{"GET /sessions:search"},
		},
		{
			name:       "--mine is the roster agent of the current session",
			sessionEnv: "ses-1",
			argv:       []string{"--mine"},
			wantAgents: []string{"ag-1"},
			wantCalls:  []string{"GET /sessions/ses-1", "GET /sessions:search"},
		},
		{
			name:       "--mine adds to --roster-agent",
			sessionEnv: "ses-1",
			argv:       []string{"--roster-agent", "ag-2", "--mine"},
			wantAgents: []string{"ag-2", "ag-1"},
			wantCalls:  []string{"GET /sessions/ses-1", "GET /sessions:search"},
		},
		{
			name:      "neither flag sends neither parameter",
			argv:      []string{"-q", "ledger"},
			wantCalls: []string{"GET /sessions:search"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, calls, query := searchRuntime(t, map[string]string{"ses-1": `{"id":"ses-1","agent_id":"ag-1"}`})
			t.Setenv("RUNTM_SESSION_ID", tc.sessionEnv)
			cmd := newSessionSearch(rt)
			cmd.SetArgs(tc.argv)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if fmt.Sprint(*calls) != fmt.Sprint(tc.wantCalls) {
				t.Errorf("calls = %v, want %v", *calls, tc.wantCalls)
			}
			if got := (*query)["roster_agent"]; fmt.Sprint(got) != fmt.Sprint(tc.wantAgents) {
				t.Errorf("roster_agent = %v, want %v", got, tc.wantAgents)
			}
			if got := query.Get("include_own"); got != tc.wantOwn {
				t.Errorf("include_own = %q, want %q", got, tc.wantOwn)
			}
		})
	}
}

func TestSessionSearchMineRefusals(t *testing.T) {
	cases := []struct {
		name       string
		sessionEnv string
		want       string
		wantCalls  []string
	}{
		{"outside a session", "", "RUNTM_SESSION_ID", nil},
		{"the session runs as no roster agent", "ses-plain", "roster agent", []string{"GET /sessions/ses-plain"}},
		{"the session cannot be read", "ses-gone", "Session not found", []string{"GET /sessions/ses-gone"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, calls, _ := searchRuntime(t, map[string]string{"ses-plain": `{"id":"ses-plain","agent_id":null}`})
			t.Setenv("RUNTM_SESSION_ID", tc.sessionEnv)
			cmd := newSessionSearch(rt)
			cmd.SetArgs([]string{"--mine"})
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one naming %q", err, tc.want)
			}
			// It must never fall through to an unfiltered search.
			if fmt.Sprint(*calls) != fmt.Sprint(tc.wantCalls) {
				t.Errorf("calls = %v, want %v", *calls, tc.wantCalls)
			}
		})
	}
}
