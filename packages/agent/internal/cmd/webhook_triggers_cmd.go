package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/runtm-ai/runtm/packages/agent/internal/client"
	"github.com/spf13/cobra"
)

// NewWebhookTriggersCommand returns `runtm-api webhook-triggers`: custom
// webhook URLs that start a run of a roster agent when anything POSTs to them.
//
// Routes (org-scoped API key):
//
//	GET    /api/v1/webhook-triggers/integrations                          integrations:read
//	POST   /api/v1/webhook-triggers/integration                           integrations:write
//	PUT    /api/v1/webhook-triggers/integration/{id}                      integrations:write
//	POST   /api/v1/webhook-triggers/integration/{id}/rotate-secret        integrations:write
//	DELETE /api/v1/webhook-triggers/integration/{id}                      integrations:write
//
// There is no single-item GET; `get` filters the list.
func NewWebhookTriggersCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "webhook-triggers",
		Aliases: []string{"webhooks"},
		Short:   "Webhook URLs that start a run of a roster agent",
		Long: `A webhook trigger gives a roster agent a URL. Each POST to it starts a run
with the payload as the prompt's input. The secret (shown only on create and
rotate-secret) is part of the URL by default; --auth-method header_token,
body_token or hmac_sha256 moves it to a header, a body field or a signature.

  runtm-api webhook-triggers create --name "Stripe disputes" --agent-id <agent_id> \
    --only-if-contains charge.dispute.created
  runtm-api webhook-triggers update <trigger_id> --skip-if-contains test_mode --enabled=false
  runtm-api webhook-triggers rotate-secret <trigger_id>

Event filters are checked before a run starts: --only-if-contains keeps
events whose payload contains any phrase; --skip-if-contains drops events that
contain any phrase (up to 10 phrases of 100 characters each, case-insensitive).
A filtered delivery starts nothing and doesn't count toward the rate limit.

update keeps what you don't pass: changing --auth-header keeps the auth method,
and changing one filter list keeps the other.`,
	}
	cmd.AddCommand(
		newWebhookTriggersList(rt),
		newWebhookTriggersGet(rt),
		newWebhookTriggersCreate(rt),
		newWebhookTriggersUpdate(rt),
		newWebhookTriggersRotateSecret(rt),
		newWebhookTriggersDelete(rt),
	)
	return cmd
}

const (
	webhookTriggersListPath = "/v1/webhook-triggers/integrations"
	webhookTriggerPath      = "/v1/webhook-triggers/integration"
)

func webhookTriggerItemPath(id string) string {
	return webhookTriggerPath + "/" + url.PathEscape(id)
}

func newWebhookTriggersList(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the org's webhook triggers",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "webhook triggers")
			if err != nil {
				return err
			}
			resp, err := c.Get(webhookTriggersListPath, nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newWebhookTriggersGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get <trigger_id>",
		Short: "One webhook trigger (filtered from the list)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "webhook triggers")
			if err != nil {
				return err
			}
			raw, err := findWebhookTrigger(c, args[0])
			if err != nil {
				return err
			}
			if raw == nil {
				return webhookTriggerNotFound(rt)
			}
			rt.WriteJSON(raw)
			return nil
		},
	}
}

// findWebhookTrigger returns one trigger from the list, or nil when no trigger
// has that ID. The API has no single-item GET.
func findWebhookTrigger(c *client.Client, id string) (json.RawMessage, error) {
	resp, err := c.Get(webhookTriggersListPath, nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Integrations []json.RawMessage `json:"integrations"`
	}
	if err := json.Unmarshal(resp, &list); err != nil {
		return nil, fmt.Errorf("unexpected list response: %w", err)
	}
	for _, raw := range list.Integrations {
		var item struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &item) == nil && item.ID == id {
			return raw, nil
		}
	}
	return nil, nil
}

func webhookTriggerNotFound(rt *Runtime) error {
	rt.WriteObject(map[string]any{
		"error": "No webhook trigger found",
		"hint":  "Run `runtm-api webhook-triggers list` to discover valid IDs.",
	})
	return errSilent
}

// webhookTriggerState is the part of a stored trigger that update merges into:
// the API replaces auth and event_filters whole, so a partial edit must carry
// the fields it doesn't change.
type webhookTriggerState struct {
	Auth         map[string]any `json:"auth"`
	EventFilters struct {
		OnlyIfContains []string `json:"only_if_contains"`
		SkipIfContains []string `json:"skip_if_contains"`
	} `json:"event_filters"`
}

// webhookTriggerFlags are shared by create and update.
type webhookTriggerFlags struct {
	name, template, githubRepo, agent string
	authMethod, authHeader, authBody  string
	onlyIf, skipIf                    []string
	configJSON                        string
}

func (f *webhookTriggerFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.name, "name", "", "Display name")
	cmd.Flags().StringVar(&f.template, "template", "", "Default template (computer) for runs")
	cmd.Flags().StringVar(&f.githubRepo, "github-repo", "", "Default GitHub repo (owner/name) for runs")
	cmd.Flags().StringVar(&f.agent, "agent", "", "Coding agent harness (default claude-code)")
	cmd.Flags().StringVar(&f.authMethod, "auth-method", "", "How the secret is checked: url_token (default), header_token, body_token, or hmac_sha256")
	cmd.Flags().StringVar(&f.authHeader, "auth-header", "", "Header that carries the secret or signature (header_token, hmac_sha256)")
	cmd.Flags().StringVar(&f.authBody, "auth-body-field", "", "Dotted JSON path of the body field that carries the secret (body_token)")
	cmd.Flags().StringArrayVar(&f.onlyIf, "only-if-contains", nil, "Start a run only if the payload contains this phrase (repeatable; any match)")
	cmd.Flags().StringArrayVar(&f.skipIf, "skip-if-contains", nil, "Skip events whose payload contains this phrase (repeatable)")
	cmd.Flags().StringVar(&f.configJSON, "config", "", "Merge raw JSON into config (e.g. teams_post)")
}

// webhookTriggerAuthOrFiltersChanged reports whether the request will carry
// auth or event_filters, the two objects the API replaces whole.
func webhookTriggerAuthOrFiltersChanged(cmd *cobra.Command) bool {
	for _, name := range []string{"auth-method", "auth-header", "auth-body-field", "only-if-contains", "skip-if-contains"} {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

// body builds the request. onlyChanged (update) sends only flags that were set.
// On update, existing is the stored trigger: auth and event_filters start from
// it, so changing one auth field or one filter list keeps the rest.
func (f *webhookTriggerFlags) body(cmd *cobra.Command, onlyChanged bool, existing *webhookTriggerState) (map[string]any, error) {
	set := func(name string) bool { return !onlyChanged || cmd.Flags().Changed(name) }
	b := map[string]any{}
	for flag, kv := range map[string][2]string{
		"name":        {"name", f.name},
		"template":    {"default_template", f.template},
		"github-repo": {"default_github_repo", f.githubRepo},
		"agent":       {"default_agent", f.agent},
	} {
		if set(flag) && (onlyChanged || kv[1] != "") {
			b[kv[0]] = kv[1]
		}
	}
	if cmd.Flags().Changed("auth-method") || cmd.Flags().Changed("auth-header") || cmd.Flags().Changed("auth-body-field") {
		auth := map[string]any{}
		if existing != nil {
			for k, v := range existing.Auth {
				if v != nil {
					auth[k] = v
				}
			}
		}
		for flag, kv := range map[string][2]string{
			"auth-method":     {"method", f.authMethod},
			"auth-header":     {"header", f.authHeader},
			"auth-body-field": {"body", f.authBody},
		} {
			if !cmd.Flags().Changed(flag) {
				continue
			}
			if kv[1] == "" {
				delete(auth, kv[0])
			} else {
				auth[kv[0]] = kv[1]
			}
		}
		b["auth"] = auth
	}
	if cmd.Flags().Changed("only-if-contains") || cmd.Flags().Changed("skip-if-contains") {
		only, skip := f.onlyIf, f.skipIf
		if existing != nil {
			if !cmd.Flags().Changed("only-if-contains") {
				only = existing.EventFilters.OnlyIfContains
			}
			if !cmd.Flags().Changed("skip-if-contains") {
				skip = existing.EventFilters.SkipIfContains
			}
		}
		if only == nil {
			only = []string{}
		}
		if skip == nil {
			skip = []string{}
		}
		b["event_filters"] = map[string]any{"only_if_contains": only, "skip_if_contains": skip}
	}
	if f.configJSON != "" {
		cfg, err := parseJSONObject(f.configJSON)
		if err != nil {
			return nil, fmt.Errorf("--config: %w", err)
		}
		b["config"] = cfg
	}
	return b, nil
}

func newWebhookTriggersCreate(rt *Runtime) *cobra.Command {
	var (
		f       webhookTriggerFlags
		agentID string
		slug    string
		secret  string
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a webhook trigger for a roster agent (secret shown once)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.name == "" || agentID == "" {
				return fmt.Errorf("--name and --agent-id are required")
			}
			body, err := f.body(cmd, false, nil)
			if err != nil {
				return err
			}
			body["agent_id"] = agentID
			if slug != "" {
				body["slug"] = slug
			}
			if secret != "" {
				body["secret"] = secret
			}
			c, _, err := requireOrgClient(rt, "webhook triggers")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(webhookTriggerPath, body)
			return runJSON(rt, resp, err)
		},
	}
	f.register(cmd)
	cmd.Flags().StringVar(&agentID, "agent-id", "", "Roster agent the trigger runs (required)")
	cmd.Flags().StringVar(&slug, "slug", "", "URL slug (default: from the name)")
	cmd.Flags().StringVar(&secret, "secret", "", "Use this secret instead of a generated one (8-512 characters)")
	return cmd
}

func newWebhookTriggersUpdate(rt *Runtime) *cobra.Command {
	var (
		f         webhookTriggerFlags
		enabled   bool
		rateLimit int
	)
	cmd := &cobra.Command{
		Use:   "update <trigger_id>",
		Short: "Change a webhook trigger; only the flags you pass are sent",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "webhook triggers")
			if err != nil {
				return err
			}
			var existing *webhookTriggerState
			if webhookTriggerAuthOrFiltersChanged(cmd) {
				raw, err := findWebhookTrigger(c, args[0])
				if err != nil {
					return err
				}
				if raw == nil {
					return webhookTriggerNotFound(rt)
				}
				existing = &webhookTriggerState{}
				if err := json.Unmarshal(raw, existing); err != nil {
					return fmt.Errorf("unexpected trigger: %w", err)
				}
			}
			body, err := f.body(cmd, true, existing)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("enabled") {
				body["enabled"] = enabled
			}
			if cmd.Flags().Changed("rate-limit") {
				body["rate_limit_per_hour"] = rateLimit
			}
			if len(body) == 0 {
				return fmt.Errorf("nothing to update: pass at least one flag")
			}
			resp, err := c.PutJSON(webhookTriggerItemPath(args[0]), body)
			return runJSON(rt, resp, err)
		},
	}
	f.register(cmd)
	cmd.Flags().BoolVar(&enabled, "enabled", true, "Turn the trigger on or off (--enabled=false)")
	cmd.Flags().IntVar(&rateLimit, "rate-limit", 0, "Runs per hour, 1-10000")
	return cmd
}

func newWebhookTriggersRotateSecret(rt *Runtime) *cobra.Command {
	var secret string
	cmd := &cobra.Command{
		Use:   "rotate-secret <trigger_id>",
		Short: "Replace the trigger's secret (the old URL stops working; new secret shown once)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "webhook triggers")
			if err != nil {
				return err
			}
			body := map[string]any{}
			if secret != "" {
				body["secret"] = secret
			}
			resp, err := c.PostJSON(webhookTriggerItemPath(args[0])+"/rotate-secret", body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&secret, "secret", "", "Use this secret instead of a generated one (8-512 characters)")
	return cmd
}

func newWebhookTriggersDelete(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <trigger_id>",
		Short: "Delete a webhook trigger (its URL stops working)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "Pass --yes when you are sure, or turn it off with update --enabled=false.",
				})
				return errSilent
			}
			c, _, err := requireOrgClient(rt, "webhook triggers")
			if err != nil {
				return err
			}
			resp, err := c.Delete(webhookTriggerItemPath(args[0]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deletion")
	return cmd
}
