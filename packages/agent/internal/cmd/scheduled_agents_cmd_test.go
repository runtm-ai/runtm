package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// findSub returns the named subcommand, or fails the test.
func findSub(t *testing.T, parent *cobra.Command, name string) *cobra.Command {
	t.Helper()
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("%s has no %q subcommand", parent.Name(), name)
	return nil
}

func TestScheduledAgentsIsRegisteredOnRoot(t *testing.T) {
	root := NewRootCommand()
	cmd := findSub(t, root, "scheduled-agents")
	// The automation primitive is easy to look for under several names.
	for _, alias := range []string{"schedules", "cron"} {
		if !cmd.HasAlias(alias) {
			t.Errorf("scheduled-agents should answer to %q", alias)
		}
	}
}

func TestScheduledAgentsSubcommands(t *testing.T) {
	cmd := NewScheduledAgentsCommand(newTestRuntime())
	for _, name := range []string{"list", "get", "create", "update", "run-now", "delete"} {
		findSub(t, cmd, name)
	}
}

func TestRunNowAliases(t *testing.T) {
	runNow := findSub(t, NewScheduledAgentsCommand(newTestRuntime()), "run-now")
	for _, alias := range []string{"run", "trigger"} {
		if !runNow.HasAlias(alias) {
			t.Errorf("run-now should answer to %q", alias)
		}
	}
}

func TestScheduledAgentPath(t *testing.T) {
	if got := scheduledAgentPath("abc-123"); got != "/v1/scheduled-agents/abc-123" {
		t.Errorf("path = %q", got)
	}
	// Ids land in the URL path; they must be escaped.
	if got := scheduledAgentPath("a b/c"); !strings.Contains(got, "a%20b%2Fc") {
		t.Errorf("path = %q, want the id escaped", got)
	}
}

// --- flag → request body --------------------------------------------------

// bodyFor parses argv against a scheduled-agent flag set and returns the
// request body it would send.
func bodyFor(t *testing.T, argv []string, onlyChanged bool) map[string]any {
	t.Helper()
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
	f.register(cmd)
	if err := cmd.Flags().Parse(argv); err != nil {
		t.Fatalf("flag parse: %v", err)
	}
	body, err := f.body(cmd, onlyChanged)
	if err != nil {
		t.Fatalf("body: %v", err)
	}
	return body
}

func TestUpdateSendsOnlyChangedFields(t *testing.T) {
	// A partial edit must not clobber the prompt or cron it never mentioned.
	body := bodyFor(t, []string{"--enabled"}, true)
	if len(body) != 1 {
		t.Fatalf("body = %#v, want only enabled", body)
	}
	if body["enabled"] != true {
		t.Errorf("enabled = %v, want true", body["enabled"])
	}
}

func TestDisabledFlagSetsEnabledFalse(t *testing.T) {
	body := bodyFor(t, []string{"--disabled"}, true)
	if body["enabled"] != false {
		t.Errorf("enabled = %v, want false", body["enabled"])
	}
}

func TestTemplateFlagMapsToOrgTemplateID(t *testing.T) {
	body := bodyFor(t, []string{"--template", "tpl-1"}, true)
	if body["org_template_id"] != "tpl-1" {
		t.Errorf("org_template_id = %v", body["org_template_id"])
	}
}

func TestSlackTargetFlagsTravelTogether(t *testing.T) {
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{Use: "x"}
	f.register(cmd)
	if err := cmd.Flags().Parse([]string{"--slack-channel", "C123"}); err != nil {
		t.Fatalf("flag parse: %v", err)
	}
	if _, err := f.body(cmd, true); err == nil {
		t.Fatal("expected an error when only one half of the Slack target is set")
	}
}

func TestSlackTargetBothSet(t *testing.T) {
	body := bodyFor(t, []string{"--slack-integration", "i-1", "--slack-channel", "C123"}, true)
	if body["slack_integration_id"] != "i-1" || body["slack_channel_id"] != "C123" {
		t.Errorf("slack target = %#v", body)
	}
}

func TestEnabledAndDisabledAreMutuallyExclusive(t *testing.T) {
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{Use: "x"}
	f.register(cmd)
	if err := cmd.Flags().Parse([]string{"--enabled", "--disabled"}); err != nil {
		t.Fatalf("flag parse: %v", err)
	}
	if _, err := f.body(cmd, true); err == nil {
		t.Fatal("expected an error for --enabled with --disabled")
	}
}

func TestCreateSendsRequiredFieldsEvenWhenUnchanged(t *testing.T) {
	body := bodyFor(t, []string{"--name", "weekly", "--cron", "0 18 * * 1", "--prompt", "go"}, false)
	for _, key := range []string{"name", "cron", "prompt"} {
		if _, ok := body[key]; !ok {
			t.Errorf("create body missing %q: %#v", key, body)
		}
	}
}

func TestAgentIDLinksTheSchedule(t *testing.T) {
	body := bodyFor(t, []string{"--agent-id", "ag-1"}, true)
	if body["agent_id"] != "ag-1" {
		t.Errorf("agent_id = %v, want ag-1", body["agent_id"])
	}
}

func TestAgentIDRejectsTemplate(t *testing.T) {
	// The API launches from the agent's template, so --template would be dropped.
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{Use: "x"}
	f.register(cmd)
	if err := cmd.Flags().Parse([]string{"--agent-id", "ag-1", "--template", "tpl-1"}); err != nil {
		t.Fatalf("flag parse: %v", err)
	}
	if _, err := f.body(cmd, true); err == nil {
		t.Fatal("expected an error for --template with --agent-id")
	}
}

func TestClearAgentIDSendsNull(t *testing.T) {
	var body map[string]any
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"update", "sched-1", "--clear-agent-id"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if v, ok := body["agent_id"]; !ok || v != nil {
		t.Errorf("body = %v, want agent_id: null", body)
	}
}

// --- one-time schedules (--run-at) and --visibility -----------------------

// fixClock pins the CLI's clock for the test, so relative times resolve to a
// known instant.
func fixClock(t *testing.T, at string) time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatalf("bad clock %q: %v", at, err)
	}
	prev := timeNow
	timeNow = func() time.Time { return now }
	t.Cleanup(func() { timeNow = prev })
	return now
}

// bodyErr is bodyFor for argv that must be refused.
func bodyErr(t *testing.T, argv []string, onlyChanged bool) error {
	t.Helper()
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{Use: "x"}
	f.register(cmd)
	if err := cmd.Flags().Parse(argv); err != nil {
		t.Fatalf("flag parse: %v", err)
	}
	_, err := f.body(cmd, onlyChanged)
	return err
}

func TestRunAtSendsOneTimeFields(t *testing.T) {
	cases := []struct {
		name      string
		now       string
		runAt     string
		wantRunAt string
		wantCron  string
	}{
		{"absolute, already UTC", "2026-07-01T12:00:00Z", "2026-07-04T16:30:00Z", "2026-07-04T16:30:00Z", "30 16 4 7 *"},
		{"absolute with an offset is sent in UTC", "2026-07-01T12:00:00Z", "2026-07-04T09:30:00-07:00", "2026-07-04T16:30:00Z", "30 16 4 7 *"},
		{"minutes from now", "2026-07-01T12:00:00Z", "30m", "2026-07-01T12:30:00Z", "30 12 1 7 *"},
		{"hours from now", "2026-07-01T12:00:00Z", "2h", "2026-07-01T14:00:00Z", "0 14 1 7 *"},
		{"days from now", "2026-07-01T12:00:00Z", "3d", "2026-07-04T12:00:00Z", "0 12 4 7 *"},
		{"relative time crosses midnight and the month", "2026-07-31T23:50:00Z", "30m", "2026-08-01T00:20:00Z", "20 0 1 8 *"},
		// A schedule fires at the start of a minute, so a time inside one is
		// rounded up: it never runs sooner than asked.
		{"seconds round up to the next minute", "2026-07-01T12:00:20Z", "30m", "2026-07-01T12:31:00Z", "31 12 1 7 *"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixClock(t, tc.now)
			body := bodyFor(t, []string{"--run-at", tc.runAt}, true)
			if body["run_once"] != true {
				t.Errorf("run_once = %v, want true", body["run_once"])
			}
			if body["run_at"] != tc.wantRunAt {
				t.Errorf("run_at = %v, want %s", body["run_at"], tc.wantRunAt)
			}
			if body["cron"] != tc.wantCron {
				t.Errorf("cron = %v, want %q", body["cron"], tc.wantCron)
			}
			// An update that only moves the time must not touch anything else.
			if len(body) != 3 {
				t.Errorf("body = %#v, want only run_once, run_at and cron", body)
			}
		})
	}
}

func TestRunAtRefusals(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	cases := []struct {
		name string
		argv []string
		want string
	}{
		{"with --cron", []string{"--run-at", "30m", "--cron", "0 18 * * 1"}, "--cron"},
		{"not a time", []string{"--run-at", "tomorrow"}, "--run-at"},
		{"unknown unit", []string{"--run-at", "3w"}, "--run-at"},
		{"zero", []string{"--run-at", "0m"}, "--run-at"},
		{"negative", []string{"--run-at", "-5m"}, "--run-at"},
		{"date without a time", []string{"--run-at", "2026-07-04"}, "--run-at"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := bodyErr(t, tc.argv, true)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one naming %s", err, tc.want)
			}
		})
	}
}

func TestVisibilityFlag(t *testing.T) {
	for _, v := range []string{"private", "team"} {
		body := bodyFor(t, []string{"--visibility", v}, true)
		if body["visibility"] != v || len(body) != 1 {
			t.Errorf("body = %#v, want only visibility %s", body, v)
		}
	}
	if err := bodyErr(t, []string{"--visibility", "public"}, true); err == nil {
		t.Error("expected an error for a visibility the API does not have")
	}
	// Unset on create, so the server default (private) applies.
	body := bodyFor(t, []string{"--name", "n", "--cron", "0 * * * *", "--prompt", "p"}, false)
	if _, ok := body["visibility"]; ok {
		t.Errorf("visibility sent when the flag was not passed: %#v", body)
	}
}

func TestResumeSessionFlag(t *testing.T) {
	// Update: only the field that was passed.
	body := bodyFor(t, []string{"--resume-session", "ses-9"}, true)
	if body["resume_session_id"] != "ses-9" || len(body) != 1 {
		t.Errorf("body = %#v, want only resume_session_id ses-9", body)
	}
	// Create: sent when passed, absent otherwise.
	create := []string{"--name", "n", "--cron", "0 * * * *", "--prompt", "p"}
	body = bodyFor(t, append(create, "--resume-session", "ses-9"), false)
	if body["resume_session_id"] != "ses-9" {
		t.Errorf("create body = %#v, want resume_session_id ses-9", body)
	}
	body = bodyFor(t, create, false)
	if _, ok := body["resume_session_id"]; ok {
		t.Errorf("resume_session_id sent when the flag was not passed: %#v", body)
	}
	if err := bodyErr(t, []string{"--resume-session", ""}, true); err == nil {
		t.Error("expected an error for an empty session id")
	}
}

// scheduleRuntime serves the scheduled-agents API and records what the
// command sent.
func scheduleRuntime(t *testing.T) (rt *Runtime, calls *[]string, body *map[string]any) {
	t.Helper()
	calls, body = &[]string{}, &map[string]any{}
	rt, _ = shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/cloud"))
		_ = json.NewDecoder(r.Body).Decode(body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"sched-1"}`)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	return rt, calls, body
}

func TestCreateWithRunAtNeedsNoCron(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls, body := scheduleRuntime(t)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--name", "ping", "--prompt", "Ask how the launch went", "--run-at", "2h", "--visibility", "team"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /v1/scheduled-agents" {
		t.Fatalf("calls = %v, want one POST", *calls)
	}
	want := map[string]any{
		"name":       "ping",
		"prompt":     "Ask how the launch went",
		"run_once":   true,
		"run_at":     "2026-07-01T14:00:00Z",
		"cron":       "0 14 1 7 *",
		"visibility": "team",
	}
	if fmt.Sprint(*body) != fmt.Sprint(want) {
		t.Errorf("body = %v\nwant   %v", *body, want)
	}
}

// A follow-up is not its own command: it is a schedule that runs once and wakes
// a conversation. An agent sets one for the conversation it is in with
// --resume-session "$RUNTM_SESSION_ID", and needs no name for it.
// wakingRuntime is a server that stores resume_session_id (supportsWake) or one
// older than this CLI, which ignores the field and answers without it.
func wakingRuntime(t *testing.T, supportsWake bool) (rt *Runtime, calls *[]string, body *map[string]any) {
	t.Helper()
	calls, body = &[]string{}, &map[string]any{}
	rt, _ = shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/cloud"))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(body)
		stored := map[string]any{"id": "sched-1"}
		if supportsWake {
			stored["resume_session_id"] = (*body)["resume_session_id"]
		}
		_ = json.NewEncoder(w).Encode(stored)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	return rt, calls, body
}

func TestAFollowUpIsAOneTimeScheduleThatWakesASession(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls, body := wakingRuntime(t, true)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--run-at", "2h", "--resume-session", "ses-1",
		"--prompt", "Check that the deploy held\nand say so in one line"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /v1/scheduled-agents" {
		t.Fatalf("calls = %v, want one POST", *calls)
	}
	want := map[string]any{
		"name":              "Check that the deploy held",
		"prompt":            "Check that the deploy held\nand say so in one line",
		"run_once":          true,
		"run_at":            "2026-07-01T14:00:00Z",
		"cron":              "0 14 1 7 *",
		"resume_session_id": "ses-1",
	}
	if fmt.Sprint(*body) != fmt.Sprint(want) {
		t.Errorf("body = %v\nwant   %v", *body, want)
	}
}

// Every sandbox updates this CLI on its own, so it can be newer than the server it
// talks to. A server from before conversations could be woken ignores
// resume_session_id and would save a one-time schedule that starts a NEW run:
// the reminder would never reach the conversation it was promised in. The CLI
// takes that schedule back and says why.
func TestAServerThatCannotWakeAConversationSchedulesNothing(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls, _ := wakingRuntime(t, false)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--run-at", "2h", "--resume-session", "ses-1", "--prompt", "Check the deploy"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--resume-session") || !strings.Contains(err.Error(), "nothing was scheduled") {
		t.Fatalf("err = %v, want one saying nothing was scheduled because of --resume-session", err)
	}
	want := []string{"POST /v1/scheduled-agents", "DELETE /v1/scheduled-agents/sched-1"}
	if fmt.Sprint(*calls) != fmt.Sprint(want) {
		t.Errorf("calls = %v, want %v", *calls, want)
	}
}

// If the schedule cannot be taken back it is still there, and will start a new
// run at its time: saying "nothing was scheduled" would be untrue. The error
// names it and how to remove it.
func TestAScheduleThatCouldNotBeTakenBackIsNamed(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, _ := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"detail":"boom"}`)
			return
		}
		fmt.Fprint(w, `{"id":"sched-1"}`)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--run-at", "2h", "--resume-session", "ses-1", "--prompt", "Check the deploy"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"sched-1", "start a NEW run", "scheduled-agents delete sched-1 --yes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v\nwant it to contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "nothing was scheduled") {
		t.Errorf("err = %v, must not say nothing was scheduled", err)
	}
}

// The server answers with the id in its own form (lower case, hyphenated). An
// id typed in another form is the same conversation, not an older server.
func TestTheSameSessionIDInAnotherFormIsNotAnOlderServer(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls := shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"sched-1","resume_session_id":"0a617ff3-9255-47df-8a3d-44273d9c6644"}`)
	})
	_ = calls
	t.Setenv("RUNTM_ORG_ID", "org_test")
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--run-at", "2h", "--resume-session", "0A617FF3925547DF8A3D44273D9C6644", "--prompt", "Check the deploy"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
}

func TestUpdatingToWakeAConversationOnAnOlderServerSaysItDidNotTake(t *testing.T) {
	rt, calls, _ := wakingRuntime(t, false)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"update", "sched-1", "--resume-session", "ses-1"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--resume-session") {
		t.Fatalf("err = %v, want one naming --resume-session", err)
	}
	if fmt.Sprint(*calls) != fmt.Sprint([]string{"PATCH /v1/scheduled-agents/sched-1"}) {
		t.Errorf("calls = %v, want only the PATCH", *calls)
	}
}

// A schedule that wakes nothing is saved as before, whatever the server's age.
func TestAScheduleThatWakesNothingNeedsNoCheck(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls, _ := wakingRuntime(t, false)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--run-at", "2h", "--prompt", "Check the deploy"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if fmt.Sprint(*calls) != fmt.Sprint([]string{"POST /v1/scheduled-agents"}) {
		t.Errorf("calls = %v, want only the POST", *calls)
	}
}

func TestAOneTimeScheduleIsNamedAfterItsPromptCutToSixtyCharacters(t *testing.T) {
	long := strings.Repeat("Ask whether the invoice went out. ", 4)
	if got := promptName(long); got != "Ask whether the invoice went out. Ask whether the invoice we" {
		t.Errorf("name = %q", got)
	}
	if got := promptName("  \n\nSecond line is the first with text  \nthird"); got != "Second line is the first with text" {
		t.Errorf("name = %q", got)
	}
}

// A schedule that repeats is something people look for by name, so it still
// needs one.
func TestARepeatingScheduleStillNeedsAName(t *testing.T) {
	rt, calls, _ := scheduleRuntime(t)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--cron", "0 18 * * 1", "--prompt", "go"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--name") {
		t.Errorf("err = %v, want one naming --name", err)
	}
	if len(*calls) != 0 {
		t.Errorf("calls = %v, want none", *calls)
	}
}

func TestThereIsNoFollowupCommand(t *testing.T) {
	root := NewRootCommand()
	for _, name := range []string{"followup", "follow-up", "followups"} {
		if found, _, err := root.Find([]string{name}); err == nil && found != root {
			t.Errorf("%q should not be a command: a follow-up is `scheduled-agents create --run-at ... --resume-session ...`", name)
		}
	}
}

func TestCreateNeedsCronOrRunAt(t *testing.T) {
	rt, calls, _ := scheduleRuntime(t)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--name", "ping", "--prompt", "go"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--run-at") {
		t.Errorf("err = %v, want one naming --cron and --run-at", err)
	}
	if len(*calls) != 0 {
		t.Errorf("calls = %v, want none", *calls)
	}
}

func TestCreateRefusesCronWithRunAt(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls, _ := scheduleRuntime(t)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"create", "--name", "ping", "--prompt", "go", "--cron", "0 18 * * 1", "--run-at", "2h"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil {
		t.Error("expected an error for --cron with --run-at")
	}
	if len(*calls) != 0 {
		t.Errorf("calls = %v, want none", *calls)
	}
}

func TestUpdateRunAtMovesAOneTimeSchedule(t *testing.T) {
	fixClock(t, "2026-07-01T12:00:00Z")
	rt, calls, body := scheduleRuntime(t)
	cmd := NewScheduledAgentsCommand(rt)
	cmd.SetArgs([]string{"update", "sched-1", "--run-at", "2026-07-02T08:15:00Z"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(*calls) != 1 || (*calls)[0] != "PATCH /v1/scheduled-agents/sched-1" {
		t.Fatalf("calls = %v, want one PATCH", *calls)
	}
	want := map[string]any{"run_once": true, "run_at": "2026-07-02T08:15:00Z", "cron": "15 8 2 7 *"}
	if fmt.Sprint(*body) != fmt.Sprint(want) {
		t.Errorf("body = %v\nwant   %v", *body, want)
	}
}

// --- skills / mcp scoping -------------------------------------------------

func TestSkillsListAcceptsTemplateScope(t *testing.T) {
	// The whole point: someone reaching for `skills list` should be able to
	// ask the template question without knowing `template skills` exists.
	list := findSub(t, NewSkillsCommand(newTestRuntime()), "list")
	if list.Flags().Lookup("template") == nil {
		t.Fatal("skills list must accept --template")
	}
	if list.Flags().Lookup("repo") == nil {
		t.Fatal("skills list must accept --repo")
	}
}

func TestMcpListAcceptsTemplateScope(t *testing.T) {
	list := findSub(t, NewMcpCommand(newTestRuntime()), "list")
	if list.Flags().Lookup("template") == nil {
		t.Fatal("mcp list must accept --template")
	}
}
