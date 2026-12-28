package cmd

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/runtm-ai/runtm/packages/agent/internal/client"
	"github.com/spf13/cobra"
)

// NewProvidersCommand returns `runtm providers` covering LLM provider API keys
// (Anthropic, OpenAI, and the org keys for the other harnesses) and the org's
// OpenCode model providers. This is deliberately separate from "integrations", which
// means external integrations (MCP servers, skills, tools, CLIs, APIs); see
// https://docs.runtm.com/build/give-it-tools. External integration OAuth flows (GitHub App,
// Slack, Linear) require browser redirects the CLI cannot drive, so they live in
// the dashboard.
//
// The backend scope is still integrations:read / integrations:write (the command
// was renamed; the scope namespace was not).
//
// Routes:
//
//	GET    /api/user/anthropic-key                            integrations:read
//	PUT    /api/user/anthropic-key                            integrations:write
//	DELETE /api/user/anthropic-key                            integrations:write
//	GET    /api/user/anthropic-key/resolved                   integrations:read
//	GET    /api/user/openai-key                               integrations:read
//	PUT    /api/user/openai-key                               integrations:write
//	DELETE /api/user/openai-key                               integrations:write
//	GET    /api/user/openai-key/resolved                      integrations:read
//	GET    /api/organizations/{org_id}/anthropic-key          integrations:read
//	PUT    /api/organizations/{org_id}/anthropic-key          integrations:write (org admin)
//	DELETE /api/organizations/{org_id}/anthropic-key          integrations:write (org admin)
//	GET    /api/organizations/{org_id}/openai-key             integrations:read
//	PUT    /api/organizations/{org_id}/openai-key             integrations:write (org admin)
//	DELETE /api/organizations/{org_id}/openai-key             integrations:write (org admin)
//	GET    /api/organizations/{org_id}/provider-keys          any member
//	GET    /api/organizations/{org_id}/provider-keys/{p}      any member
//	PUT    /api/organizations/{org_id}/provider-keys/{p}      integrations:write (org admin)
//	DELETE /api/organizations/{org_id}/provider-keys/{p}      integrations:write (org admin)
//	GET    /api/organizations/{org_id}/opencode-providers     any member
//	PUT    /api/organizations/{org_id}/opencode-providers/{id} integrations:write (org admin)
//	DELETE /api/organizations/{org_id}/opencode-providers/{id} integrations:write (org admin)
//
// The personal keys for the other harnesses (/api/user/provider-keys/*) are
// dashboard-only: the backend accepts no API key there.
func NewProvidersCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "providers",
		Short: "Manage LLM provider keys (user + org scope) and OpenCode providers",
		Long: `Stores encrypted LLM provider API keys used by sessions when no per-session
override is set. Use --org-scope with an org-scoped API key to manage org-wide
keys (admin/owner role required).

  runtm-api providers anthropic set --api-key sk-ant-...            # your own key
  runtm-api providers anthropic set --org-scope --api-key ... --policy enforced
  runtm-api providers org list                                      # every other harness's org key
  runtm-api providers org set gemini --api-key ...
  runtm-api providers opencode set acme-gw --kind custom --base-url https://llm.acme.com/v1 \
    --api-key ... --model acme-large=Acme Large

This is separate from external integrations (MCP servers, skills, tools, CLIs,
APIs); for those, see https://docs.runtm.com/build/give-it-tools. GitHub/Slack/Linear OAuth
installations also live in the dashboard, not here.

See https://docs.runtm.com/cloud-api/provider-keys for the schema.`,
	}
	cmd.AddCommand(
		newProviderKeyCommand(rt, "anthropic"),
		newProviderKeyCommand(rt, "openai"),
		newOrgProviderKeysCommand(rt),
		newOpenCodeProvidersCommand(rt),
	)
	return cmd
}

// newProviderKeyCommand builds the `anthropic` / `openai` subcommand trees.
// Each has get/set/delete plus a `resolved` variant for the personal scope only
// (the resolved endpoint follows team -> user precedence).
func newProviderKeyCommand(rt *Runtime, provider string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   provider,
		Short: fmt.Sprintf("Manage the %s provider key", provider),
	}
	cmd.AddCommand(
		newProviderGet(rt, provider),
		newProviderSet(rt, provider),
		newProviderDelete(rt, provider),
		newProviderResolved(rt, provider),
	)
	return cmd
}

func newProviderGet(rt *Runtime, provider string) *cobra.Command {
	var orgScope bool
	cmd := &cobra.Command{
		Use:   "get",
		Short: fmt.Sprintf("Inspect stored %s key (masked)", provider),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, path, err := providerKeyPath(rt, provider, orgScope, "")
			if err != nil {
				return err
			}
			resp, err := c.Get(path, nil)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&orgScope, "org-scope", false, "Read org-level key (requires an org-scoped key)")
	return cmd
}

func newProviderSet(rt *Runtime, provider string) *cobra.Command {
	var (
		orgScope bool
		apiKey   string
		policy   string
	)
	cmd := &cobra.Command{
		Use:   "set",
		Short: fmt.Sprintf("Store a new %s key", provider),
		RunE: func(cmd *cobra.Command, args []string) error {
			if apiKey == "" {
				return fmt.Errorf("--api-key is required")
			}
			c, path, err := providerKeyPath(rt, provider, orgScope, "")
			if err != nil {
				return err
			}
			body := map[string]any{"api_key": apiKey}
			if policy != "" {
				body["policy"] = policy
			}
			resp, err := c.PutJSON(path, body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&orgScope, "org-scope", false, "Write to org-level key (requires an org-scoped key and admin role)")
	cmd.Flags().StringVar(&apiKey, "api-key", "", "Raw provider API key (required)")
	cmd.Flags().StringVar(&policy, "policy", "", "Org policy: 'individual' (members use their own key) or 'enforced' (the org key first) (org only)")
	_ = cmd.MarkFlagRequired("api-key")
	return cmd
}

func newProviderDelete(rt *Runtime, provider string) *cobra.Command {
	var orgScope bool
	cmd := &cobra.Command{
		Use:   "delete",
		Short: fmt.Sprintf("Remove the stored %s key", provider),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, path, err := providerKeyPath(rt, provider, orgScope, "")
			if err != nil {
				return err
			}
			resp, err := c.Delete(path)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&orgScope, "org-scope", false, "Delete org-level key (requires an org-scoped key and admin role)")
	return cmd
}

func newProviderResolved(rt *Runtime, provider string) *cobra.Command {
	return &cobra.Command{
		Use:   "resolved",
		Short: fmt.Sprintf("Show which %s key would be used (team override -> user fallback)", provider),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, path, err := providerKeyPath(rt, provider, false, "/resolved")
			if err != nil {
				return err
			}
			resp, err := c.Get(path, nil)
			return runJSON(rt, resp, err)
		},
	}
}

// providerKeyPath builds /api/user/{provider}-key or /api/organizations/{org}/{provider}-key
// plus an optional suffix (e.g. "/resolved").
func providerKeyPath(rt *Runtime, provider string, orgScope bool, suffix string) (*client.Client, string, error) {
	if orgScope {
		c, creds, err := requireOrgClient(rt, "org provider keys")
		if err != nil {
			return nil, "", err
		}
		return c, "/organizations/" + url.PathEscape(creds.OrganizationID) + "/" + provider + "-key" + suffix, nil
	}
	c, _, err := rt.Client()
	if err != nil {
		return nil, "", err
	}
	return c, "/user/" + provider + "-key" + suffix, nil
}

// orgPrefix returns an org-bound client and /organizations/{org_id}.
func orgPrefix(rt *Runtime, what string) (*client.Client, string, error) {
	c, creds, err := requireOrgClient(rt, what)
	if err != nil {
		return nil, "", err
	}
	return c, "/organizations/" + url.PathEscape(creds.OrganizationID), nil
}

// newOrgProviderKeysCommand builds `providers org`: the org's keys for every
// provider other than Anthropic and OpenAI (cursor, devin, gemini, copilot,
// cline, moonshot, glm-bedrock, kimi-bedrock, deepseek-bedrock).
func newOrgProviderKeysCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "org",
		Short: "The org's keys for the other harnesses (cursor, devin, gemini, copilot, cline, moonshot, glm-bedrock, kimi-bedrock, deepseek-bedrock)",
		Long: `Org-wide provider keys for the harnesses beyond Claude Code and Codex. Members
read them (masked); org admins set and remove them. With policy 'enforced',
sessions use the org key before anyone's own.`,
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "Every provider's org key status",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, prefix, err := orgPrefix(rt, "org provider keys")
			if err != nil {
				return err
			}
			resp, err := c.Get(prefix+"/provider-keys", nil)
			return runJSON(rt, resp, err)
		},
	}
	get := &cobra.Command{
		Use:   "get <provider>",
		Short: "One provider's org key status (masked)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, prefix, err := orgPrefix(rt, "org provider keys")
			if err != nil {
				return err
			}
			resp, err := c.Get(prefix+"/provider-keys/"+url.PathEscape(args[0]), nil)
			return runJSON(rt, resp, err)
		},
	}
	var apiKey, policy, region string
	set := &cobra.Command{
		Use:   "set <provider>",
		Short: "Store the org's key and/or policy for a provider (org admin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{"policy": policy}
			if policy != "individual" && policy != "enforced" {
				return fmt.Errorf("--policy must be individual or enforced")
			}
			if apiKey != "" {
				body["api_key"] = apiKey
			}
			if region != "" {
				body["region"] = region
			}
			c, prefix, err := orgPrefix(rt, "org provider keys")
			if err != nil {
				return err
			}
			resp, err := c.PutJSON(prefix+"/provider-keys/"+url.PathEscape(args[0]), body)
			return runJSON(rt, resp, err)
		},
	}
	set.Flags().StringVar(&apiKey, "api-key", "", "Provider API key (required for --policy enforced when none is stored)")
	set.Flags().StringVar(&policy, "policy", "individual", "'individual' (members use their own key) or 'enforced' (the org key first)")
	set.Flags().StringVar(&region, "region", "", "AWS region, for glm-bedrock, kimi-bedrock and deepseek-bedrock")
	del := &cobra.Command{
		Use:   "delete <provider>",
		Short: "Remove the org's key for a provider (org admin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, prefix, err := orgPrefix(rt, "org provider keys")
			if err != nil {
				return err
			}
			resp, err := c.Delete(prefix + "/provider-keys/" + url.PathEscape(args[0]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.AddCommand(list, get, set, del)
	return cmd
}

// newOpenCodeProvidersCommand builds `providers opencode`: model providers
// the org adds to OpenCode, either Google Vertex AI (kind catalog, id
// google-vertex) or an OpenAI-compatible gateway (kind custom, id ending -gw).
func newOpenCodeProvidersCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "opencode",
		Short: "The org's OpenCode model providers (Google Vertex AI or a custom gateway)",
		Long: `Model providers every member's and agent's OpenCode sessions can use. Members
list them; org admins add, edit and remove them. Keys are never returned.

  runtm-api providers opencode set acme-gw --kind custom --base-url https://llm.acme.com/v1 \
    --api-key ... --model acme-large --model acme-small="Acme Small"
  runtm-api providers opencode set google-vertex --kind catalog --project my-proj \
    --location us-east5 --service-account runtm@my-proj.iam.gserviceaccount.com --family anthropic

'set' replaces the provider's whole entry; a request without --api-key or
--access-token keeps the stored one (unless the base URL changed).`,
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "The org's OpenCode providers and the identity Vertex service accounts must trust",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, prefix, err := orgPrefix(rt, "OpenCode providers")
			if err != nil {
				return err
			}
			resp, err := c.Get(prefix+"/opencode-providers", nil)
			return runJSON(rt, resp, err)
		},
	}
	cmd.AddCommand(list, newOpenCodeProviderSet(rt), newOpenCodeProviderDelete(rt))
	return cmd
}

func newOpenCodeProviderSet(rt *Runtime) *cobra.Command {
	var (
		kind, name, baseURL, apiKey                    string
		project, location, serviceAccount, accessToken string
		models, families                               []string
		rawJSON                                        string
	)
	cmd := &cobra.Command{
		Use:   "set <provider_id>",
		Short: "Add or replace an OpenCode provider (org admin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var body map[string]any
			if rawJSON != "" {
				b, err := parseJSONObject(rawJSON)
				if err != nil {
					return fmt.Errorf("--json: %w", err)
				}
				body = b
			} else {
				if kind != "catalog" && kind != "custom" {
					return fmt.Errorf("--kind must be catalog (google-vertex) or custom (an id ending -gw)")
				}
				body = map[string]any{"kind": kind, "models": openCodeModels(models)}
				for k, v := range map[string]string{
					"name": name, "base_url": baseURL, "api_key": apiKey, "project": project,
					"location": location, "service_account": serviceAccount, "access_token": accessToken,
				} {
					if v != "" {
						body[k] = v
					}
				}
				if len(families) > 0 {
					body["families"] = families
				}
			}
			c, prefix, err := orgPrefix(rt, "OpenCode providers")
			if err != nil {
				return err
			}
			resp, err := c.PutJSON(prefix+"/opencode-providers/"+url.PathEscape(args[0]), body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "catalog (Google Vertex AI) or custom (OpenAI-compatible gateway)")
	cmd.Flags().StringVar(&name, "name", "", "Display name (custom)")
	cmd.Flags().StringVar(&baseURL, "base-url", "", "Gateway's http(s) base URL (custom)")
	cmd.Flags().StringVar(&apiKey, "api-key", "", "Gateway API key (custom); omit to keep the stored one")
	cmd.Flags().StringArrayVar(&models, "model", nil, "Model id, or id=Display Name (repeatable; at least one for custom)")
	cmd.Flags().StringVar(&project, "project", "", "Google Cloud project (catalog)")
	cmd.Flags().StringVar(&location, "location", "", "Vertex location: a region, us, eu or global (catalog)")
	cmd.Flags().StringVar(&serviceAccount, "service-account", "", "Your service account the org's identity mints tokens for (catalog)")
	cmd.Flags().StringVar(&accessToken, "access-token", "", "A pasted Vertex access token, used until it expires (catalog)")
	cmd.Flags().StringArrayVar(&families, "family", nil, "Model family that runs on Vertex: anthropic, gemini, zai, moonshot or deepseek (deepseek needs --location global) (repeatable; catalog)")
	cmd.Flags().StringVar(&rawJSON, "json", "", "The whole request body as JSON (overrides the flags; needed for model costs)")
	return cmd
}

// openCodeModels turns ["id", "id=Name"] into [{"id":..., "name":...}].
func openCodeModels(specs []string) []map[string]any {
	out := []map[string]any{}
	for _, spec := range specs {
		id, name, hasName := strings.Cut(spec, "=")
		m := map[string]any{"id": id}
		if hasName && name != "" {
			m["name"] = name
		}
		out = append(out, m)
	}
	return out
}

func newOpenCodeProviderDelete(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <provider_id>",
		Short: "Remove an OpenCode provider (org admin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "Sessions using its models stop working. Pass --yes when you are sure.",
				})
				return errSilent
			}
			c, prefix, err := orgPrefix(rt, "OpenCode providers")
			if err != nil {
				return err
			}
			resp, err := c.Delete(prefix + "/opencode-providers/" + url.PathEscape(args[0]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deletion")
	return cmd
}
