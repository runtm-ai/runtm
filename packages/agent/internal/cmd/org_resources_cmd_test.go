package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// orgResRuntime serves canned JSON for every route and records each
// "METHOD path" and the last request body. The org is set so org-scoped
// commands skip the /v1/me bootstrap.
func orgResRuntime(t *testing.T, reply string) (rt *Runtime, calls *[]string, body *map[string]any) {
	t.Helper()
	calls, body = &[]string{}, &map[string]any{}
	rt, _ = shareRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/cloud"))
		*body = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, reply)
	})
	t.Setenv("RUNTM_ORG_ID", "org_test")
	return rt, calls, body
}

func orgResExec(t *testing.T, cmd *cobra.Command, argv ...string) error {
	t.Helper()
	cmd.SetArgs(argv)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return cmd.Execute()
}

func orgResWantCall(t *testing.T, calls []string, want string) {
	t.Helper()
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("calls = %v, want [%s]", calls, want)
	}
}

func orgResWantBody(t *testing.T, got map[string]any, want string) {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != fmt.Sprint(w) {
		t.Errorf("body = %v\nwant   %v", got, w)
	}
}

func TestSupportTicketCommentAndClose(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	if err := orgResExec(t, NewSupportCommand(rt), "tickets", "comment", "t1", "--body", "still broken"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "POST /v1/support/tickets/t1/comments")
	orgResWantBody(t, *body, `{"body":"still broken"}`)

	*calls = nil
	if err := orgResExec(t, NewSupportCommand(rt), "tickets", "update", "t1", "--status", "closed"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "PATCH /v1/support/tickets/t1")
	orgResWantBody(t, *body, `{"status":"closed"}`)
}

func TestSupportTicketDeleteNeedsYes(t *testing.T) {
	rt, calls, _ := orgResRuntime(t, `{}`)
	if err := orgResExec(t, NewSupportCommand(rt), "tickets", "delete", "t1"); err != errSilent {
		t.Fatalf("err = %v, want errSilent", err)
	}
	if len(*calls) != 0 {
		t.Errorf("deleted without --yes: %v", *calls)
	}
}

func TestWebhookTriggerCreateSendsEventFilters(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	err := orgResExec(t, NewWebhookTriggersCommand(rt), "create", "--name", "Disputes", "--agent-id", "a1",
		"--only-if-contains", "charge.dispute.created", "--auth-method", "header_token", "--auth-header", "X-Token")
	if err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "POST /v1/webhook-triggers/integration")
	orgResWantBody(t, *body, `{"name":"Disputes","agent_id":"a1",
		"auth":{"method":"header_token","header":"X-Token"},
		"event_filters":{"only_if_contains":["charge.dispute.created"],"skip_if_contains":[]}}`)
}

func TestWebhookTriggerUpdateSendsOnlyChangedFlags(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	if err := orgResExec(t, NewWebhookTriggersCommand(rt), "update", "w1", "--enabled=false", "--rate-limit", "5"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "PUT /v1/webhook-triggers/integration/w1")
	orgResWantBody(t, *body, `{"enabled":false,"rate_limit_per_hour":5}`)
}

// The API replaces auth and event_filters whole, so update must carry the
// stored fields the flags don't change.
const webhookTriggerStored = `{"available":true,"integrations":[{"id":"w1",
	"auth":{"enabled":true,"method":"hmac_sha256","header":"X-Signature","body":null},
	"event_filters":{"only_if_contains":["charge.dispute.created"],"skip_if_contains":["livemode:false"]}}]}`

func TestWebhookTriggerUpdateKeepsTheOtherEventFilter(t *testing.T) {
	rt, calls, body := orgResRuntime(t, webhookTriggerStored)
	if err := orgResExec(t, NewWebhookTriggersCommand(rt), "update", "w1", "--skip-if-contains", "test_mode"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /v1/webhook-triggers/integrations", "PUT /v1/webhook-triggers/integration/w1"}; fmt.Sprint(*calls) != fmt.Sprint(want) {
		t.Fatalf("calls = %v, want %v", *calls, want)
	}
	orgResWantBody(t, *body, `{"event_filters":{"only_if_contains":["charge.dispute.created"],"skip_if_contains":["test_mode"]}}`)
}

func TestWebhookTriggerUpdateHeaderKeepsTheAuthMethod(t *testing.T) {
	rt, _, body := orgResRuntime(t, webhookTriggerStored)
	if err := orgResExec(t, NewWebhookTriggersCommand(rt), "update", "w1", "--auth-header", "X-New-Signature"); err != nil {
		t.Fatal(err)
	}
	orgResWantBody(t, *body, `{"auth":{"enabled":true,"method":"hmac_sha256","header":"X-New-Signature"}}`)
}

func TestWebhookTriggerUpdateUnknownIDSendsNothing(t *testing.T) {
	rt, calls, _ := orgResRuntime(t, `{"available":true,"integrations":[]}`)
	if err := orgResExec(t, NewWebhookTriggersCommand(rt), "update", "w9", "--auth-method", "url_token"); err != errSilent {
		t.Fatalf("err = %v, want errSilent", err)
	}
	orgResWantCall(t, *calls, "GET /v1/webhook-triggers/integrations")
}

func TestWebhookTriggerGetFiltersTheList(t *testing.T) {
	rt, calls, _ := orgResRuntime(t, `{"available":true,"integrations":[{"id":"w1","slug":"a"},{"id":"w2","slug":"b"}]}`)
	cmd := NewWebhookTriggersCommand(rt)
	if err := orgResExec(t, cmd, "get", "w2"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "GET /v1/webhook-triggers/integrations")
	if out := rt.Stdout.(fmt.Stringer).String(); !strings.Contains(out, `"slug": "b"`) || strings.Contains(out, `"slug": "a"`) {
		t.Errorf("stdout = %s, want only w2", out)
	}
}

func TestEvalSettingsSetSendsOnlyChangedFlags(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	if err := orgResExec(t, NewEvalSettingsCommand(rt), "set", "--grader", "sonnet", "--read-steps=false"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "PATCH /v1/eval-settings")
	orgResWantBody(t, *body, `{"grader":"sonnet","read_steps":false}`)
}

func TestSessionRetentionSetDefaultSendsNull(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	if err := orgResExec(t, NewSessionRetentionCommand(rt), "set", "--default"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "PATCH /v1/session-retention")
	if v, ok := (*body)["retention_days"]; !ok || v != nil {
		t.Errorf("body = %v, want retention_days: null", *body)
	}
	if err := orgResExec(t, NewSessionRetentionCommand(rt), "set", "--days", "2000"); err == nil {
		t.Error("expected an error for --days over 1095")
	}
}

func TestOrgProviderKeySet(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	if err := orgResExec(t, NewProvidersCommand(rt), "org", "set", "kimi-bedrock", "--api-key", "abcdefgh12", "--region", "us-east-1"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "PUT /organizations/org_test/provider-keys/kimi-bedrock")
	orgResWantBody(t, *body, `{"api_key":"abcdefgh12","policy":"individual","region":"us-east-1"}`)
}

func TestOpenCodeCustomProviderSet(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	err := orgResExec(t, NewProvidersCommand(rt), "opencode", "set", "acme-gw", "--kind", "custom",
		"--base-url", "https://llm.acme.com/v1", "--model", "acme-large", "--model", "acme-small=Acme Small")
	if err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "PUT /organizations/org_test/opencode-providers/acme-gw")
	orgResWantBody(t, *body, `{"kind":"custom","base_url":"https://llm.acme.com/v1",
		"models":[{"id":"acme-large"},{"id":"acme-small","name":"Acme Small"}]}`)
}

func TestToolsExtraRotateAndTest(t *testing.T) {
	rt, calls, body := orgResRuntime(t, `{}`)
	tools := &cobra.Command{Use: "tools"}
	tools.AddCommand(newToolsExtraCommands(rt)...)
	if err := orgResExec(t, tools, "rotate", "k1", "--auth-method", "api_key", "--credentials", `{"api_key":"x"}`); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "POST /knowledge/integrations/k1:rotate")
	orgResWantBody(t, *body, `{"auth_method":"api_key","credentials":{"api_key":"x"}}`)

	*calls = nil
	if err := orgResExec(t, tools, "test", "k1"); err != nil {
		t.Fatal(err)
	}
	orgResWantCall(t, *calls, "POST /knowledge/integrations/k1:test")
}
