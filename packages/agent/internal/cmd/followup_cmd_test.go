package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

// followupAPI fakes the resources a follow-up touches: sessions (read),
// scheduled agents (list, get, create, delete) and email integrations (list).
type followupAPI struct {
	sessions  map[string]string // session id -> GET /sessions/{id} body
	schedules []map[string]any  // rows of GET /v1/scheduled-agents
	// emailIntegrations is the GET /v1/email/integrations body; "" answers
	// 403, as for a key without integrations:read.
	emailIntegrations string
	calls             []string       // "METHOD path", in order
	created           map[string]any // body of the POST, once one is made
	// createdResponse is what the POST answers; "" answers a bare row. The
	// server decides the post target for an agent's own key, so its answer
	// can differ from what was sent.
	createdResponse string
}

func (api *followupAPI) runtime(t *testing.T) (*Runtime, *bytes.Buffer) {
	t.Helper()
	rt, stdout := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/cloud")
		api.calls = append(api.calls, r.Method+" "+path)
		w.Header().Set("Content-Type", "application/json")
		notFound := func() {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"detail":"Not found"}`)
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/sessions/"):
			body, ok := api.sessions[strings.TrimPrefix(path, "/sessions/")]
			if !ok {
				notFound()
				return
			}
			fmt.Fprint(w, body)
		case r.Method == http.MethodGet && path == "/v1/email/integrations":
			if api.emailIntegrations == "" {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"detail":"Missing required scope: integrations:read"}`)
				return
			}
			fmt.Fprint(w, api.emailIntegrations)
		case r.Method == http.MethodGet && path == scheduledAgentsPath:
			_ = json.NewEncoder(w).Encode(map[string]any{"agents": api.schedules})
		case r.Method == http.MethodPost && path == scheduledAgentsPath:
			_ = json.NewDecoder(r.Body).Decode(&api.created)
			w.WriteHeader(http.StatusCreated)
			if api.createdResponse != "" {
				fmt.Fprint(w, api.createdResponse)
				return
			}
			fmt.Fprint(w, `{"id":"fu-new","enabled":true}`)
		case r.Method == http.MethodGet && strings.HasPrefix(path, scheduledAgentsPath+"/"):
			for _, row := range api.schedules {
				if row["id"] == strings.TrimPrefix(path, scheduledAgentsPath+"/") {
					_ = json.NewEncoder(w).Encode(row)
					return
				}
			}
			notFound()
		case r.Method == http.MethodDelete && strings.HasPrefix(path, scheduledAgentsPath+"/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, path)
			notFound()
		}
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	return rt, stdout
}

// run executes `followup <argv>` and returns its error and parsed stdout.
func (api *followupAPI) run(t *testing.T, argv ...string) (map[string]any, error) {
	t.Helper()
	rt, stdout := api.runtime(t)
	cmd := NewFollowupCommand(rt)
	cmd.SetArgs(argv)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	var out map[string]any
	if err == nil {
		if jerr := json.Unmarshal(stdout.Bytes(), &out); jerr != nil {
			t.Fatalf("stdout is not a JSON object: %v (%s)", jerr, stdout.String())
		}
	}
	return out, err
}

func (api *followupAPI) posted() bool {
	return api.created != nil
}

// The session bodies mirror GET /api/sessions/{id}: source_metadata is the
// trigger that launched the session, and its metadata is what that surface
// stamped (for Slack: channel, thread_ts, integration_id, ...; for email:
// inbox_id, inbox_email, thread_id, message_id, from, subject).
const (
	// Another agent's conversation.
	otherAgentSession = `{"id":"ses-other","agent_id":"ag-2","visibility":"team","source":"slack",
		"source_metadata":{"type":"slack","metadata":{"channel":"C0ZZZ","integration_id":"int-9"}}}`
	// The org's email integrations, as GET /api/v1/email/integrations lists them.
	emailIntegrationsList = `{"available":true,"integrations":[
		{"id":"em-0","name":"Sales","inbox_email":"sales@agents.runtm.com","inbox_id":"inbox-0","enabled":true},
		{"id":"em-1","name":"Donna","inbox_email":"donna@agents.runtm.com","inbox_id":"inbox-1","enabled":true}]}`
	slackDMSession = `{"id":"ses-dm","agent_id":"ag-1","visibility":"private","source":"slack",
		"source_metadata":{"type":"slack","external_id":"D0AAA:1719.1","context_label":"Slack thread",
		"metadata":{"channel":"D0AAA","thread_ts":"1719.1","team_id":"T1","integration_id":"int-1","channel_type":"im"}}}`
	slackChannelSession = `{"id":"ses-chan","agent_id":"ag-1","visibility":"team","source":"slack",
		"source_metadata":{"type":"slack","external_id":"C0BBB:1719.2","context_label":"Slack thread",
		"metadata":{"channel":"C0BBB","thread_ts":"1719.2","team_id":"T1","integration_id":"int-1","channel_type":"channel"}}}`
	webSession   = `{"id":"ses-web","agent_id":"ag-1","visibility":"team","source":"web_ui","source_metadata":{"type":"web_ui","external_id":null,"context_label":null,"metadata":{}}}`
	emailSession = `{"id":"ses-mail","agent_id":"ag-1","visibility":"team","source":"email",
		"source_metadata":{"type":"email","external_id":"thr-1","context_label":"Email thread",
		"metadata":{"inbox_id":"inbox-1","inbox_email":"donna@agents.runtm.com","thread_id":"thr-1","message_id":"msg-1","from":"Ana <ana@acme.com>","subject":"Renewal"}}}`
	// A Slack session from before integration_id was stamped.
	oldSlackSession = `{"id":"ses-old","agent_id":"ag-1","visibility":"team","source":"slack","source_metadata":{"type":"slack","metadata":{"channel":"C0BBB"}}}`
	plainSession    = `{"id":"ses-plain","agent_id":null,"visibility":"private","source":"web_ui","source_metadata":null}`
)

func newFollowupAPI() *followupAPI {
	return &followupAPI{
		sessions: map[string]string{
			"ses-dm":    slackDMSession,
			"ses-chan":  slackChannelSession,
			"ses-web":   webSession,
			"ses-mail":  emailSession,
			"ses-old":   oldSlackSession,
			"ses-plain": plainSession,
			"ses-other": otherAgentSession,
		},
		emailIntegrations: emailIntegrationsList,
	}
}

// followupRow is one scheduled agent as the list returns it.
func followupRow(id, agentID string, enabled bool) map[string]any {
	return map[string]any{
		"id": id, "name": followupNamePrefix + "check " + id, "agent_id": agentID,
		"enabled": enabled, "run_once": true, "run_at": "2026-07-02T09:00:00Z",
	}
}

func pendingFollowups(n int, agentID string) []map[string]any {
	rows := make([]map[string]any, n)
	for i := range rows {
		rows[i] = followupRow(fmt.Sprintf("fu-%s-%d", agentID, i), agentID, true)
	}
	return rows
}

func TestFollowupIsRegisteredOnRoot(t *testing.T) {
	followup := findSub(t, NewRootCommand(), "followup")
	for _, name := range []string{"list", "cancel"} {
		findSub(t, followup, name)
	}
}

func TestFollowupInASlackConversation(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "ses-dm")
	api := newFollowupAPI()

	out, err := api.run(t, "--at", "2h", "--note", "Check that the deploy held")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	// The session is read once; the list is for the pending count.
	wantCalls := []string{"GET /sessions/ses-dm", "GET /v1/scheduled-agents", "POST /v1/scheduled-agents"}
	if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
		t.Errorf("calls = %v, want %v", api.calls, wantCalls)
	}
	want := map[string]any{
		"name": "Follow-up: Check that the deploy held",
		"prompt": "Check that the deploy held\n\n" +
			"This is a follow-up set from session ses-dm. If you need context, read that session first: runtm-api session history ses-dm",
		"agent_id": "ag-1",
		// A follow-up set in a private DM stays private, and posts back to it.
		"visibility":           "private",
		"slack_integration_id": "int-1",
		"slack_channel_id":     "D0AAA",
		// It wakes this conversation; the Slack target is for when the
		// session has ended and the server falls back to a fresh run.
		"resume_session_id": "ses-dm",
		"run_once":          true,
		"run_at":            "2026-07-01T14:00:00Z",
		"cron":              "0 14 1 7 *",
	}
	if fmt.Sprint(api.created) != fmt.Sprint(want) {
		t.Errorf("body = %v\nwant   %v", api.created, want)
	}
	if out["id"] != "fu-new" {
		t.Errorf("stdout should carry the created schedule, got %v", out)
	}
	if posts, _ := out["posts_to"].(string); !strings.Contains(posts, "D0AAA") {
		t.Errorf("posts_to = %q, want it to name the Slack channel", posts)
	}
}

// postTarget is the post-target fields of a created follow-up, as
// "key=value" pairs, so a test can compare the whole target at once.
func postTarget(body map[string]any) string {
	var got []string
	for _, key := range []string{"slack_integration_id", "slack_channel_id", "email_integration_id", "email_to"} {
		if v, ok := body[key]; ok {
			got = append(got, fmt.Sprintf("%s=%v", key, v))
		}
	}
	return strings.Join(got, " ")
}

func TestFollowupPostTargetFollowsTheConversation(t *testing.T) {
	cases := []struct {
		name           string
		session        string
		wantVisibility string
		wantTarget     string // "" = none: Only in Runs
		wantPostsTo    string
	}{
		{"Slack channel", "ses-chan", "team", "slack_integration_id=int-1 slack_channel_id=C0BBB", "C0BBB"},
		{"Slack DM", "ses-dm", "private", "slack_integration_id=int-1 slack_channel_id=D0AAA", "D0AAA"},
		{"email conversation", "ses-mail", "team", "email_integration_id=em-1 email_to=ana@acme.com", "ana@acme.com"},
		{"dashboard session", "ses-web", "team", "", "Only in Runs"},
		{"Slack session without an integration id", "ses-old", "team", "", "Only in Runs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixClock(t, "2026-07-01T12:00:00Z")
			t.Setenv("RUNTM_SESSION_ID", tc.session)
			api := newFollowupAPI()
			out, err := api.run(t, "--at", "30m", "--note", "Ask if the invoice went out")
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if api.created["visibility"] != tc.wantVisibility {
				t.Errorf("visibility = %v, want %s", api.created["visibility"], tc.wantVisibility)
			}
			if got := postTarget(api.created); got != tc.wantTarget {
				t.Errorf("post target = %q, want %q", got, tc.wantTarget)
			}
			// The output says where the result goes, or that it goes nowhere.
			if posts, _ := out["posts_to"].(string); !strings.Contains(posts, tc.wantPostsTo) {
				t.Errorf("posts_to = %q, want it to mention %q", posts, tc.wantPostsTo)
			}
		})
	}
}

// An email conversation's session names its inbox and its sender, not the
// email integration the schedule needs: that is looked up by inbox.
func TestFollowupEmailTarget(t *testing.T) {
	mailSession := func(inbox, from string) string {
		meta, _ := json.Marshal(map[string]any{"inbox_id": inbox, "inbox_email": "donna@agents.runtm.com", "thread_id": "thr-1", "from": from})
		return `{"id":"ses-mail","agent_id":"ag-1","visibility":"team","source":"email","source_metadata":{"type":"email","external_id":"thr-1","metadata":` + string(meta) + `}}`
	}
	cases := []struct {
		name         string
		session      string
		integrations string // "" = the list answers 403
		argv         []string
		wantTarget   string
		wantLookup   bool // whether email integrations are listed
	}{
		{"sender with a display name", mailSession("inbox-1", "Ana Ruiz <ana@acme.com>"), emailIntegrationsList, nil,
			"email_integration_id=em-1 email_to=ana@acme.com", true},
		{"bare sender address", mailSession("inbox-1", "ana@acme.com"), emailIntegrationsList, nil,
			"email_integration_id=em-1 email_to=ana@acme.com", true},
		// The org's masking rules run over this metadata: a masked sender
		// is not an address, so there is nobody to send to.
		{"masked sender", mailSession("inbox-1", "Ana Ruiz <[email]>"), emailIntegrationsList, nil, "", false},
		{"partly masked sender", mailSession("inbox-1", "ana@[customer-domain]"), emailIntegrationsList, nil, "", false},
		{"no sender", mailSession("inbox-1", ""), emailIntegrationsList, nil, "", false},
		{"no integration has that inbox", mailSession("inbox-gone", "ana@acme.com"), emailIntegrationsList, nil, "", true},
		{"the key cannot list integrations", mailSession("inbox-1", "ana@acme.com"), "", nil, "", true},
		{"a Slack target from flags wins", mailSession("inbox-1", "ana@acme.com"), emailIntegrationsList,
			[]string{"--slack-integration", "int-2", "--slack-channel", "C0CCC"},
			"slack_integration_id=int-2 slack_channel_id=C0CCC", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixClock(t, "2026-07-01T12:00:00Z")
			t.Setenv("RUNTM_SESSION_ID", "ses-mail")
			api := newFollowupAPI()
			api.sessions["ses-mail"] = tc.session
			api.emailIntegrations = tc.integrations
			out, err := api.run(t, append([]string{"--at", "2h", "--note", "Ask if the invoice went out"}, tc.argv...)...)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			// Whatever happens to the target, the follow-up is still set.
			if !api.posted() {
				t.Fatal("expected the follow-up to be created")
			}
			if got := postTarget(api.created); got != tc.wantTarget {
				t.Errorf("post target = %q, want %q", got, tc.wantTarget)
			}
			posts, _ := out["posts_to"].(string)
			if tc.wantTarget == "" && !strings.Contains(posts, "Only in Runs") {
				t.Errorf("posts_to = %q, want it to say Only in Runs", posts)
			}
			if lookedUp := strings.Contains(fmt.Sprint(api.calls), "GET /v1/email/integrations"); lookedUp != tc.wantLookup {
				t.Errorf("calls = %v, email integrations listed = %v, want %v", api.calls, lookedUp, tc.wantLookup)
			}
		})
	}
}

// Inside a roster agent's session the key is the agent's own: it cannot list
// email integrations, and the server takes the post target from the
// conversation itself. posts_to has to say what the server saved, not what
// the CLI could work out.
func TestFollowupPostsToIsWhatTheServerSaved(t *testing.T) {
	mailSession := `{"id":"ses-mail","agent_id":"ag-1","visibility":"team","source":"email",
		"source_metadata":{"type":"email","metadata":{"inbox_id":"inbox-1","from":"ana@acme.com"}}}`
	cases := []struct {
		name     string
		session  string
		response string
		want     string
	}{
		{"an email target the key could not look up", mailSession,
			`{"id":"fu-new","email_integration_id":"em-1","email_to":"ana@acme.com"}`, "Email to ana@acme.com"},
		{"a Slack target", slackDMSession,
			`{"id":"fu-new","slack_integration_id":"int-1","slack_channel_id":"D0AAA"}`, "Slack channel D0AAA"},
		// What was sent is not what counts: the server dropped the target.
		{"no target saved", slackDMSession, `{"id":"fu-new","slack_channel_id":null}`, "Only in Runs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixClock(t, "2026-07-01T12:00:00Z")
			t.Setenv("RUNTM_SESSION_ID", "ses-x")
			api := newFollowupAPI()
			api.sessions["ses-x"] = tc.session
			api.emailIntegrations = "" // an agent's own key: the list answers 403
			api.createdResponse = tc.response
			out, err := api.run(t, "--at", "2h", "--note", "Ask if the invoice went out")
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if posts, _ := out["posts_to"].(string); !strings.HasPrefix(posts, tc.want) {
				t.Errorf("posts_to = %q, want it to start with %q", posts, tc.want)
			}
		})
	}
}

func TestFollowupWakesItsConversationUnlessFresh(t *testing.T) {
	cases := []struct {
		name       string
		sessionEnv string
		argv       []string
		wantResume any // nil = resume_session_id is not sent
	}{
		{"by default", "ses-dm", nil, "ses-dm"},
		{"--fresh starts a new run", "ses-dm", []string{"--fresh"}, nil},
		{"outside a session there is nothing to wake", "", []string{"--agent-id", "ag-1"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixClock(t, "2026-07-01T12:00:00Z")
			t.Setenv("RUNTM_SESSION_ID", tc.sessionEnv)
			api := newFollowupAPI()
			if _, err := api.run(t, append([]string{"--at", "2h", "--note", "n"}, tc.argv...)...); err != nil {
				t.Fatalf("execute: %v", err)
			}
			got, sent := api.created["resume_session_id"]
			if sent != (tc.wantResume != nil) || got != tc.wantResume {
				t.Errorf("resume_session_id = %v (sent: %v), want %v", got, sent, tc.wantResume)
			}
		})
	}
	// --fresh changes nothing else: the Slack target still comes from the session.
	t.Run("--fresh keeps the post target", func(t *testing.T) {
		fixClock(t, "2026-07-01T12:00:00Z")
		t.Setenv("RUNTM_SESSION_ID", "ses-dm")
		api := newFollowupAPI()
		if _, err := api.run(t, "--at", "2h", "--note", "n", "--fresh"); err != nil {
			t.Fatalf("execute: %v", err)
		}
		if got := postTarget(api.created); got != "slack_integration_id=int-1 slack_channel_id=D0AAA" {
			t.Errorf("post target = %q, want the session's Slack DM", got)
		}
	})
}

func TestFollowupSessionWakesAnotherConversation(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")

	t.Run("of the same agent: that session's agent, visibility and target", func(t *testing.T) {
		t.Setenv("RUNTM_SESSION_ID", "ses-dm")
		api := newFollowupAPI()
		if _, err := api.run(t, "--at", "2h", "--note", "Tell them the fix shipped", "--session", "ses-chan"); err != nil {
			t.Fatalf("execute: %v", err)
		}
		// Both sessions are read: the one to wake, and this one for its agent.
		wantCalls := []string{"GET /sessions/ses-chan", "GET /sessions/ses-dm", "GET /v1/scheduled-agents", "POST /v1/scheduled-agents"}
		if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
			t.Errorf("calls = %v, want %v", api.calls, wantCalls)
		}
		want := map[string]any{
			"name": "Follow-up: Tell them the fix shipped",
			"prompt": "Tell them the fix shipped\n\n" +
				"This is a follow-up for session ses-chan, set from session ses-dm. If you need context, read session ses-chan first: runtm-api session history ses-chan",
			"agent_id":             "ag-1",
			"visibility":           "team", // ses-chan's, not the private DM's
			"slack_integration_id": "int-1",
			"slack_channel_id":     "C0BBB",
			"resume_session_id":    "ses-chan",
			"run_once":             true,
			"run_at":               "2026-07-01T14:00:00Z",
			"cron":                 "0 14 1 7 *",
		}
		if fmt.Sprint(api.created) != fmt.Sprint(want) {
			t.Errorf("body = %v\nwant   %v", api.created, want)
		}
	})

	t.Run("of another agent is refused", func(t *testing.T) {
		t.Setenv("RUNTM_SESSION_ID", "ses-dm")
		api := newFollowupAPI()
		_, err := api.run(t, "--at", "2h", "--note", "n", "--session", "ses-other")
		if err == nil || !strings.Contains(err.Error(), "different agent") {
			t.Errorf("err = %v, want a refusal naming a different agent", err)
		}
		if api.posted() {
			t.Errorf("a follow-up into another agent's conversation was created: %v", api.created)
		}
		wantCalls := []string{"GET /sessions/ses-other", "GET /sessions/ses-dm"}
		if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
			t.Errorf("calls = %v, want %v", api.calls, wantCalls)
		}
	})

	t.Run("from a session with no roster agent is refused", func(t *testing.T) {
		t.Setenv("RUNTM_SESSION_ID", "ses-plain")
		api := newFollowupAPI()
		_, err := api.run(t, "--at", "2h", "--note", "n", "--session", "ses-chan")
		if err == nil || !strings.Contains(err.Error(), "different agent") {
			t.Errorf("err = %v, want a refusal naming a different agent", err)
		}
		if api.posted() {
			t.Error("expected no follow-up")
		}
	})

	t.Run("naming the current session reads it once", func(t *testing.T) {
		t.Setenv("RUNTM_SESSION_ID", "ses-dm")
		api := newFollowupAPI()
		if _, err := api.run(t, "--at", "2h", "--note", "n", "--session", "ses-dm"); err != nil {
			t.Fatalf("execute: %v", err)
		}
		wantCalls := []string{"GET /sessions/ses-dm", "GET /v1/scheduled-agents", "POST /v1/scheduled-agents"}
		if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
			t.Errorf("calls = %v, want %v", api.calls, wantCalls)
		}
		if api.created["resume_session_id"] != "ses-dm" {
			t.Errorf("resume_session_id = %v, want ses-dm", api.created["resume_session_id"])
		}
	})

	t.Run("outside a session needs no --agent-id", func(t *testing.T) {
		t.Setenv("RUNTM_SESSION_ID", "")
		api := newFollowupAPI()
		if _, err := api.run(t, "--at", "2h", "--note", "Tell them the fix shipped", "--session", "ses-chan"); err != nil {
			t.Fatalf("execute: %v", err)
		}
		wantCalls := []string{"GET /sessions/ses-chan", "GET /v1/scheduled-agents", "POST /v1/scheduled-agents"}
		if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
			t.Errorf("calls = %v, want %v", api.calls, wantCalls)
		}
		if api.created["agent_id"] != "ag-1" || api.created["resume_session_id"] != "ses-chan" {
			t.Errorf("body = %v, want ses-chan's agent and resume_session_id", api.created)
		}
		wantPrompt := "Tell them the fix shipped\n\n" +
			"This is a follow-up for session ses-chan. If you need context, read session ses-chan first: runtm-api session history ses-chan"
		if api.created["prompt"] != wantPrompt {
			t.Errorf("prompt = %q\nwant     %q", api.created["prompt"], wantPrompt)
		}
	})

	t.Run("--fresh still takes the other session's target", func(t *testing.T) {
		t.Setenv("RUNTM_SESSION_ID", "ses-dm")
		api := newFollowupAPI()
		if _, err := api.run(t, "--at", "2h", "--note", "n", "--session", "ses-chan", "--fresh"); err != nil {
			t.Fatalf("execute: %v", err)
		}
		if _, sent := api.created["resume_session_id"]; sent {
			t.Errorf("resume_session_id sent with --fresh: %v", api.created)
		}
		if got := postTarget(api.created); got != "slack_integration_id=int-1 slack_channel_id=C0BBB" {
			t.Errorf("post target = %q, want ses-chan's channel", got)
		}
	})
}

func TestFollowupRefusals(t *testing.T) {
	cases := []struct {
		name      string
		argv      []string
		pending   int // pending follow-ups the agent already has
		want      string
		wantCalls int // requests made before refusing
	}{
		{"a past time", []string{"--at", "2026-07-01T11:00:00Z", "--note", "n"}, 0, "between 2 minutes and 30 days", 0},
		{"under two minutes", []string{"--at", "1m", "--note", "n"}, 0, "between 2 minutes and 30 days", 0},
		{"more than 30 days out", []string{"--at", "31d", "--note", "n"}, 0, "between 2 minutes and 30 days", 0},
		{"more than 30 days out, absolute", []string{"--at", "2026-07-31T12:01:00Z", "--note", "n"}, 0, "between 2 minutes and 30 days", 0},
		{"not a time", []string{"--at", "soon", "--note", "n"}, 0, "--at", 0},
		{"no time", []string{"--note", "n"}, 0, "--at", 0},
		{"an oversized note", []string{"--at", "2h", "--note", strings.Repeat("é", followupMaxNote+1)}, 0, "500 characters", 0},
		{"no note", []string{"--at", "2h"}, 0, "--note", 0},
		{"a blank note", []string{"--at", "2h", "--note", "  \n "}, 0, "--note", 0},
		{"half a Slack target", []string{"--at", "2h", "--note", "n", "--slack-channel", "C1"}, 0, "together", 0},
		{"an eleventh pending one", []string{"--at", "2h", "--note", "n"}, followupMaxPending, "10 pending", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixClock(t, "2026-07-01T12:00:00Z")
			t.Setenv("RUNTM_SESSION_ID", "ses-dm")
			api := newFollowupAPI()
			api.schedules = pendingFollowups(tc.pending, "ag-1")
			_, err := api.run(t, tc.argv...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one naming %q", err, tc.want)
			}
			if api.posted() {
				t.Errorf("a refused follow-up was created: %v", api.created)
			}
			if len(api.calls) != tc.wantCalls {
				t.Errorf("calls = %v, want %d", api.calls, tc.wantCalls)
			}
		})
	}
}

func TestFollowupAcceptsTheLimitsThemselves(t *testing.T) {
	cases := []struct {
		name string
		argv []string
	}{
		{"two minutes", []string{"--at", "2m", "--note", "n"}},
		{"thirty days", []string{"--at", "30d", "--note", "n"}},
		{"a 500 character note", []string{"--at", "2h", "--note", strings.Repeat("é", followupMaxNote)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Seconds on the clock: a relative time rounds up to the next
			// minute, which must not push "30d" past the limit.
			fixClock(t, "2026-07-01T12:00:40Z")
			t.Setenv("RUNTM_SESSION_ID", "ses-dm")
			api := newFollowupAPI()
			if _, err := api.run(t, tc.argv...); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !api.posted() {
				t.Error("expected the follow-up to be created")
			}
		})
	}
}

func TestFollowupPendingLimitCountsOnlyThisAgentsPendingFollowups(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "ses-dm")
	api := newFollowupAPI()
	api.schedules = append(pendingFollowups(followupMaxPending-1, "ag-1"),
		// None of these count against ag-1's ten:
		followupRow("other-agent", "ag-2", true),  // another agent's
		followupRow("already-ran", "ag-1", false), // ran, so it is off
		map[string]any{"id": "weekly", "name": "Follow-up: weekly", "agent_id": "ag-1", "enabled": true, "run_once": false}, // recurring
		map[string]any{"id": "launch", "name": "launch-check", "agent_id": "ag-1", "enabled": true, "run_once": true},       // not a follow-up
	)
	if _, err := api.run(t, "--at", "2h", "--note", "n"); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !api.posted() {
		t.Error("nine pending follow-ups should leave room for a tenth")
	}
}

func TestFollowupOutsideASession(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "")

	t.Run("requires --agent-id", func(t *testing.T) {
		api := newFollowupAPI()
		_, err := api.run(t, "--at", "2h", "--note", "n")
		if err == nil || !strings.Contains(err.Error(), "--agent-id") {
			t.Errorf("err = %v, want one naming --agent-id", err)
		}
		if len(api.calls) != 0 {
			t.Errorf("calls = %v, want none", api.calls)
		}
	})

	t.Run("takes the agent and the Slack target from flags", func(t *testing.T) {
		api := newFollowupAPI()
		out, err := api.run(t, "--at", "2026-07-03T09:00:00Z", "--note", "Post the weekly numbers",
			"--agent-id", "ag-9", "--slack-integration", "int-2", "--slack-channel", "C0CCC")
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		wantCalls := []string{"GET /v1/scheduled-agents", "POST /v1/scheduled-agents"}
		if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
			t.Errorf("calls = %v, want %v", api.calls, wantCalls)
		}
		// No session to point at, so the prompt is just the note; no
		// visibility, so the server default applies.
		want := map[string]any{
			"name":                 "Follow-up: Post the weekly numbers",
			"prompt":               "Post the weekly numbers",
			"agent_id":             "ag-9",
			"slack_integration_id": "int-2",
			"slack_channel_id":     "C0CCC",
			"run_once":             true,
			"run_at":               "2026-07-03T09:00:00Z",
			"cron":                 "0 9 3 7 *",
		}
		if fmt.Sprint(api.created) != fmt.Sprint(want) {
			t.Errorf("body = %v\nwant   %v", api.created, want)
		}
		if posts, _ := out["posts_to"].(string); !strings.Contains(posts, "C0CCC") {
			t.Errorf("posts_to = %q, want it to name the channel", posts)
		}
	})
}

func TestFollowupFlagsWinOverTheSession(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "ses-dm")
	api := newFollowupAPI()
	_, err := api.run(t, "--at", "2h", "--note", "n", "--fresh", "--agent-id", "ag-2",
		"--slack-integration", "int-2", "--slack-channel", "C0CCC")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if api.created["agent_id"] != "ag-2" || api.created["slack_integration_id"] != "int-2" || api.created["slack_channel_id"] != "C0CCC" {
		t.Errorf("body = %v, want the flags' agent and Slack target", api.created)
	}
	// Visibility has no flag: it still follows the session.
	if api.created["visibility"] != "private" {
		t.Errorf("visibility = %v, want the session's", api.created["visibility"])
	}
}

// Only a conversation's own agent can be woken into it, so another agent
// needs --fresh.
func TestFollowupAnotherAgentCannotWakeTheSession(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "ses-dm")
	api := newFollowupAPI()
	_, err := api.run(t, "--at", "2h", "--note", "n", "--agent-id", "ag-2")
	if err == nil || !strings.Contains(err.Error(), "--fresh") {
		t.Errorf("err = %v, want one pointing at --fresh", err)
	}
	if api.posted() {
		t.Errorf("expected no follow-up, got %v", api.created)
	}
}

func TestFollowupInASessionWithoutARosterAgent(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "ses-plain")
	api := newFollowupAPI()
	_, err := api.run(t, "--at", "2h", "--note", "n")
	if err == nil || !strings.Contains(err.Error(), "--agent-id") {
		t.Errorf("err = %v, want one naming --agent-id", err)
	}
	if api.posted() {
		t.Error("a follow-up with no agent to run as must not be created")
	}
}

func TestFollowupNameIsAShortSingleLine(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	t.Setenv("RUNTM_SESSION_ID", "ses-dm")
	api := newFollowupAPI()
	note := "Check the deploy:\n  - error rate\n  - p95 latency\n" + strings.Repeat("and the queue depth too, ", 12)
	if _, err := api.run(t, "--at", "2h", "--note", note); err != nil {
		t.Fatalf("execute: %v", err)
	}
	name, _ := api.created["name"].(string)
	if !strings.HasPrefix(name, "Follow-up: Check the deploy: - error rate - p95 latency") {
		t.Errorf("name = %q, want the note on one line after the prefix", name)
	}
	// The API caps a name at 128 characters.
	if n := utf8.RuneCountInString(name); n > 128 || strings.ContainsAny(name, "\n\t") {
		t.Errorf("name = %q (%d characters), want one line of at most 128", name, n)
	}
	if prompt, _ := api.created["prompt"].(string); !strings.HasPrefix(prompt, strings.TrimSpace(note)+"\n\n") {
		t.Errorf("prompt should carry the whole note, got %q", prompt)
	}
}

func TestFollowupList(t *testing.T) {
	schedules := []map[string]any{
		followupRow("mine-pending", "ag-1", true),
		followupRow("mine-ran", "ag-1", false),
		followupRow("theirs-pending", "ag-2", true),
		{"id": "weekly", "name": "Follow-up: weekly", "agent_id": "ag-1", "enabled": true, "run_once": false},
		{"id": "launch", "name": "launch-check", "agent_id": "ag-1", "enabled": true, "run_once": true},
	}
	cases := []struct {
		name       string
		sessionEnv string
		argv       []string
		want       []string
		wantCalls  []string
	}{
		{"inside a session: that agent's pending ones", "ses-dm", nil,
			[]string{"mine-pending"}, []string{"GET /sessions/ses-dm", "GET /v1/scheduled-agents"}},
		{"--all adds the ones that already ran", "ses-dm", []string{"--all"},
			[]string{"mine-pending", "mine-ran"}, []string{"GET /sessions/ses-dm", "GET /v1/scheduled-agents"}},
		{"--agent-id picks the agent", "ses-dm", []string{"--agent-id", "ag-2"},
			[]string{"theirs-pending"}, []string{"GET /v1/scheduled-agents"}},
		{"outside a session: every agent's", "", nil,
			[]string{"mine-pending", "theirs-pending"}, []string{"GET /v1/scheduled-agents"}},
		{"a session without a roster agent: every agent's", "ses-plain", nil,
			[]string{"mine-pending", "theirs-pending"}, []string{"GET /sessions/ses-plain", "GET /v1/scheduled-agents"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUNTM_SESSION_ID", tc.sessionEnv)
			api := newFollowupAPI()
			api.schedules = schedules
			out, err := api.run(t, append([]string{"list"}, tc.argv...)...)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			var got []string
			rows, _ := out["followups"].([]any)
			for _, row := range rows {
				got = append(got, fmt.Sprint(row.(map[string]any)["id"]))
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Errorf("followups = %v, want %v", got, tc.want)
			}
			if out["count"] != float64(len(tc.want)) {
				t.Errorf("count = %v, want %d", out["count"], len(tc.want))
			}
			if fmt.Sprint(api.calls) != fmt.Sprint(tc.wantCalls) {
				t.Errorf("calls = %v, want %v", api.calls, tc.wantCalls)
			}
		})
	}
}

func TestFollowupListIsAnEmptyArrayWhenThereAreNone(t *testing.T) {
	t.Setenv("RUNTM_SESSION_ID", "")
	api := newFollowupAPI()
	rt, stdout := api.runtime(t)
	cmd := NewFollowupCommand(rt)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	// [] rather than null, so `jq '.followups[]'` works on an empty list.
	if !strings.Contains(stdout.String(), `"followups": []`) {
		t.Errorf("stdout = %s, want an empty followups array", stdout.String())
	}
}

func TestFollowupCancel(t *testing.T) {
	schedules := []map[string]any{
		followupRow("fu-1", "ag-1", true),
		{"id": "weekly", "name": "Follow-up: weekly", "agent_id": "ag-1", "enabled": true, "run_once": false},
		{"id": "launch", "name": "launch-check", "agent_id": "ag-1", "enabled": true, "run_once": true},
	}

	t.Run("deletes a follow-up", func(t *testing.T) {
		api := newFollowupAPI()
		api.schedules = schedules
		out, err := api.run(t, "cancel", "fu-1")
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		wantCalls := []string{"GET /v1/scheduled-agents/fu-1", "DELETE /v1/scheduled-agents/fu-1"}
		if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
			t.Errorf("calls = %v, want %v", api.calls, wantCalls)
		}
		if out["id"] != "fu-1" || out["cancelled"] != true {
			t.Errorf("stdout = %v, want the id and cancelled: true", out)
		}
	})

	// `followup cancel` must not be a way to delete an ordinary schedule.
	for _, id := range []string{"weekly", "launch"} {
		t.Run("refuses the schedule "+id, func(t *testing.T) {
			api := newFollowupAPI()
			api.schedules = schedules
			_, err := api.run(t, "cancel", id)
			if err == nil || !strings.Contains(err.Error(), "not a follow-up") {
				t.Errorf("err = %v, want it to say this is not a follow-up", err)
			}
			wantCalls := []string{"GET /v1/scheduled-agents/" + id}
			if fmt.Sprint(api.calls) != fmt.Sprint(wantCalls) {
				t.Errorf("calls = %v, want %v (no DELETE)", api.calls, wantCalls)
			}
		})
	}

	t.Run("an unknown id is the API's 404", func(t *testing.T) {
		api := newFollowupAPI()
		_, err := api.run(t, "cancel", "nope")
		if err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("err = %v, want the 404", err)
		}
	})
}

func TestFollowupRejectsAnUnknownSubcommand(t *testing.T) {
	api := newFollowupAPI()
	if _, err := api.run(t, "set", "--at", "2h", "--note", "n"); err == nil {
		t.Error("expected an error for a positional argument")
	}
	if len(api.calls) != 0 {
		t.Errorf("calls = %v, want none", api.calls)
	}
}
