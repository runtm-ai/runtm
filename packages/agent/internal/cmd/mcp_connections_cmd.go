package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"

	"github.com/spf13/cobra"
)

// MCP server connections: the credentials a session uses to reach an MCP
// server, stored separately from the server itself so each person, agent or
// the whole org can sign in with its own identity. Backend routes live under
// /api/agent-directives/{id}/connections (backend/app/api/agent_directives/
// connections.py).

const connectionScopeHelp = `Scopes:
  personal  only you; the default. Any member can create, edit and delete their
            own personal connections, OAuth sign-in included.
  agent     one roster agent's sessions (--agent-id). Admin only.
  org       everyone in the org. Admin only.

An admin can switch personal connections off for a server
('runtm-api tools personal-policy set --disable-mcp <server_id>'). A server
that can't register an OAuth client automatically needs an admin to set up
its OAuth app first ('runtm-api mcp oauth-app set').`

func mcpConnectionsPath(serverID string) string {
	return directivePath(serverID) + "/connections"
}

func mcpConnectionPath(serverID, connectionID string) string {
	return mcpConnectionsPath(serverID) + "/" + url.PathEscape(connectionID)
}

// newMcpConnectionsCommand returns `runtm-api mcp connections`.
func newMcpConnectionsCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connections",
		Aliases: []string{"connection", "conn"},
		Short:   "Connect to an MCP server as yourself, an agent, or the org",
		Long: `Manage the credentials sessions use to reach an MCP server. A connection
holds a token, headers, env vars, or an OAuth sign-in; the server itself
(created with 'runtm-api mcp create') holds none of them.

` + connectionScopeHelp,
	}
	cmd.AddCommand(
		newMcpConnectionsList(rt),
		newMcpConnectionsGet(rt),
		newMcpConnectionsCreate(rt),
		newMcpConnectionsUpdate(rt),
		newMcpConnectionsDelete(rt),
		newMcpConnectionsOAuth(rt),
		newMcpConnectionsDetectAuth(rt),
	)
	return cmd
}

func newMcpConnectionsList(rt *Runtime) *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:   "list [<server_id>]",
		Short: "List the connections you can see (all servers, or one)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !slices.Contains([]string{"", "all", "personal", "org", "agent"}, scope) {
				return fmt.Errorf("invalid --scope %q (expected personal, org, agent or all)", scope)
			}
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			path := "/agent-directives/connections"
			if len(args) == 1 {
				path = mcpConnectionsPath(args[0])
			}
			resp, err := c.Get(path, nil)
			if err != nil || scope == "" || scope == "all" {
				return runJSON(rt, resp, err)
			}
			filtered, ferr := filterConnectionsByScope(resp, scope)
			if ferr != nil {
				return ferr
			}
			return runJSON(rt, filtered, nil)
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "all", "Only this scope: personal, org, agent or all")
	return cmd
}

// filterConnectionsByScope keeps the connections of one scope. The backend
// has no scope filter; a row's scope is implied by which owner field is set.
func filterConnectionsByScope(resp []byte, scope string) ([]byte, error) {
	var body struct {
		Connections []map[string]any `json:"connections"`
	}
	if err := json.Unmarshal(resp, &body); err != nil {
		return nil, fmt.Errorf("decode connections: %w", err)
	}
	kept := []map[string]any{}
	for _, conn := range body.Connections {
		if connectionScope(conn) == scope {
			kept = append(kept, conn)
		}
	}
	return json.Marshal(map[string]any{"connections": kept})
}

func connectionScope(conn map[string]any) string {
	if v, _ := conn["user_id"].(string); v != "" {
		return "personal"
	}
	if v, _ := conn["agent_id"].(string); v != "" {
		return "agent"
	}
	return "org"
}

func newMcpConnectionsGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get <server_id> <connection_id>",
		Short: "Get a connection (credentials are never returned)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			resp, err := c.Get(mcpConnectionPath(args[0], args[1]), nil)
			return runJSON(rt, resp, err)
		},
	}
}

// mcpCredentialFlags are the three static credential shapes the backend
// accepts. Exactly one is used per connection.
type mcpCredentialFlags struct {
	token   string
	headers []string
	env     []string
}

func (f *mcpCredentialFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.token, "token", "", "Bearer token, sent as the Authorization header")
	cmd.Flags().StringArrayVar(&f.headers, "header", nil, "HTTP header as KEY=VALUE (repeatable)")
	cmd.Flags().StringArrayVar(&f.env, "env", nil, "Env var for a stdio server as KEY=VALUE (repeatable)")
}

// resolve returns the auth_kind and credentials map, or "" when no credential
// flag was given.
func (f *mcpCredentialFlags) resolve() (string, map[string]string, error) {
	set := 0
	for _, given := range []bool{f.token != "", len(f.headers) > 0, len(f.env) > 0} {
		if given {
			set++
		}
	}
	if set > 1 {
		return "", nil, fmt.Errorf("pass only one of --token, --header or --env")
	}
	switch {
	case f.token != "":
		return "api_token", map[string]string{"token": f.token}, nil
	case len(f.headers) > 0:
		hdr, err := parseKeyVals(f.headers)
		return "headers", hdr, err
	case len(f.env) > 0:
		env, err := parseKeyVals(f.env)
		return "env", env, err
	}
	return "", nil, nil
}

func validateConnectionScope(scope, agentID string) error {
	switch scope {
	case "personal", "org":
		if agentID != "" {
			return fmt.Errorf("--agent-id only applies to --scope agent")
		}
	case "agent":
		if agentID == "" {
			return fmt.Errorf("--scope agent requires --agent-id")
		}
	default:
		return fmt.Errorf("invalid --scope %q (expected personal, org or agent)", scope)
	}
	return nil
}

func newMcpConnectionsCreate(rt *Runtime) *cobra.Command {
	var (
		creds       mcpCredentialFlags
		scope       string
		agentID     string
		displayName string
	)
	cmd := &cobra.Command{
		Use:   "create <server_id>",
		Short: "Connect with a token, headers or env vars",
		Long: `Store a static credential for an MCP server. For OAuth sign-in use
'runtm-api mcp connections oauth' instead.

Examples:
  runtm-api mcp connections create <server_id> --token "$ZENDESK_TOKEN"
  runtm-api mcp connections create <server_id> --scope org --header X-Api-Key=abc
  runtm-api mcp connections create <server_id> --scope agent --agent-id <agent_id> \
    --env API_KEY=abc

` + connectionScopeHelp,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateConnectionScope(scope, agentID); err != nil {
				return err
			}
			kind, credentials, err := creds.resolve()
			if err != nil {
				return err
			}
			if kind == "" {
				return fmt.Errorf("pass a credential: --token, --header or --env")
			}
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			body := map[string]any{
				"auth_kind":   kind,
				"auth_method": kind,
				"scope":       scope,
				"credentials": credentials,
			}
			if agentID != "" {
				body["agent_id"] = agentID
			}
			if displayName != "" {
				body["display_name"] = displayName
			}
			resp, err := c.PostJSON(mcpConnectionsPath(args[0]), body)
			return runJSON(rt, resp, err)
		},
	}
	creds.register(cmd)
	cmd.Flags().StringVar(&scope, "scope", "personal", "Scope: personal, org or agent")
	cmd.Flags().StringVar(&agentID, "agent-id", "", "Roster agent the connection belongs to (with --scope agent)")
	cmd.Flags().StringVar(&displayName, "display-name", "", "Label for the connection")
	return cmd
}

func newMcpConnectionsUpdate(rt *Runtime) *cobra.Command {
	var (
		creds       mcpCredentialFlags
		displayName string
	)
	cmd := &cobra.Command{
		Use:   "update <server_id> <connection_id>",
		Short: "Rename a connection or replace its credentials",
		Long: `Rename a connection or replace its credentials. Members can update their own
personal connections; anything else needs an admin. The credential kind
(token, headers or env) can't change; delete and recreate instead.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, credentials, err := creds.resolve()
			if err != nil {
				return err
			}
			body := map[string]any{}
			if credentials != nil {
				body["credentials"] = credentials
			}
			if cmd.Flags().Changed("display-name") {
				body["display_name"] = displayName
			}
			if len(body) == 0 {
				return fmt.Errorf("pass at least one field to update (--display-name, --token, --header, --env)")
			}
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			resp, err := c.PatchJSON(mcpConnectionPath(args[0], args[1]), body)
			return runJSON(rt, resp, err)
		},
	}
	creds.register(cmd)
	cmd.Flags().StringVar(&displayName, "display-name", "", "New label")
	return cmd
}

func newMcpConnectionsDelete(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <server_id> <connection_id>",
		Short: "Disconnect (members: own personal connections only)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "Pass --yes when you are sure.",
				})
				return errSilent
			}
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			resp, err := c.Delete(mcpConnectionPath(args[0], args[1]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deletion")
	return cmd
}

func newMcpConnectionsOAuth(rt *Runtime) *cobra.Command {
	var (
		scope       string
		agentID     string
		displayName string
	)
	cmd := &cobra.Command{
		Use:   "oauth <server_id>",
		Short: "Start an OAuth sign-in and print the URL to open",
		Long: `Start an OAuth sign-in to an MCP server. Prints {"install_url", "state"}.

A person finishes the sign-in: they open install_url in a browser where they
are signed in to app.runtm.com as the same user, with the same org active.
The provider redirects back to the dashboard, which stores the connection.
Check it with 'runtm-api mcp connections list <server_id>'.

If the server can't register an OAuth client automatically, the call fails
with MCP_DCR_UNSUPPORTED; an admin sets up the app with
'runtm-api mcp oauth-app set' first.

` + connectionScopeHelp,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateConnectionScope(scope, agentID); err != nil {
				return err
			}
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			body := map[string]any{"auth_method": "oauth", "scope": scope}
			if agentID != "" {
				body["agent_id"] = agentID
			}
			if displayName != "" {
				body["display_name"] = displayName
			}
			resp, err := c.PostJSON(mcpConnectionsPath(args[0])+":begin-oauth", body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "personal", "Scope: personal, org or agent")
	cmd.Flags().StringVar(&agentID, "agent-id", "", "Roster agent the connection belongs to (with --scope agent)")
	cmd.Flags().StringVar(&displayName, "display-name", "", "Label for the connection")
	return cmd
}

func newMcpConnectionsDetectAuth(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "detect-auth <server_id>",
		Short: `Ask the server how it signs in: {"method": "oauth"} or "api_token"`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "MCP connections")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(mcpConnectionsPath(args[0])+":detect-auth", map[string]any{})
			return runJSON(rt, resp, err)
		},
	}
}

// ---------------------------------------------------------------------------
// mcp oauth-app: the OAuth client an MCP server signs in with
// ---------------------------------------------------------------------------

func mcpOAuthAppPath(serverID string) string {
	return directivePath(serverID) + "/oauth-client"
}

// newMcpOAuthAppCommand returns `runtm-api mcp oauth-app`.
func newMcpOAuthAppCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "oauth-app",
		Short: "Set the OAuth app an MCP server signs in with (admin)",
		Long: `Most OAuth MCP servers register a client automatically on first sign-in.
When one can't (or your IdP is Okta or another OAuth 2.0 server you control),
an admin sets the org's own OAuth app here. Members can then sign in with
'runtm-api mcp connections oauth'.

'get' also prints redirect_uri: register it as the app's sign-in redirect URI.`,
	}
	cmd.AddCommand(newMcpOAuthAppGet(rt), newMcpOAuthAppSet(rt), newMcpOAuthAppDelete(rt))
	return cmd
}

func newMcpOAuthAppGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get <server_id>",
		Short: "Show the server's OAuth app and the redirect URI to register",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "MCP OAuth apps")
			if err != nil {
				return err
			}
			resp, err := c.Get(mcpOAuthAppPath(args[0]), nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newMcpOAuthAppSet(rt *Runtime) *cobra.Command {
	var (
		provider       string
		oktaDomain     string
		authServerID   string
		issuer         string
		clientID       string
		clientSecret   string
		clearSecret    bool
		scopes         []string
		sendResourceID bool
	)
	cmd := &cobra.Command{
		Use:   "set <server_id>",
		Short: "Use the org's own OAuth app for this server (admin)",
		Long: `Replace the server's OAuth app with the org's own. Admin only.

Examples:
  runtm-api mcp oauth-app set <server_id> --provider okta \
    --okta-domain acme.okta.com --client-id 0oa... --client-secret ...
  runtm-api mcp oauth-app set <server_id> --provider custom \
    --issuer https://auth.example.com --client-id abc --scope read --scope write

Leave out --client-secret to keep the stored one (same client id). Pass
--clear-client-secret for a public, PKCE-only client.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch provider {
			case "okta":
				if oktaDomain == "" {
					return fmt.Errorf("--provider okta requires --okta-domain")
				}
			case "custom":
				if issuer == "" {
					return fmt.Errorf("--provider custom requires --issuer")
				}
			default:
				return fmt.Errorf("invalid --provider %q (expected okta or custom)", provider)
			}
			c, _, err := requireOrgClient(rt, "MCP OAuth apps")
			if err != nil {
				return err
			}
			body := map[string]any{"provider": provider, "client_id": clientID}
			if oktaDomain != "" {
				body["okta_domain"] = oktaDomain
			}
			if cmd.Flags().Changed("authorization-server-id") {
				body["authorization_server_id"] = authServerID
			}
			if issuer != "" {
				body["issuer"] = issuer
			}
			if clientSecret != "" {
				body["client_secret"] = clientSecret
			}
			if clearSecret {
				body["clear_client_secret"] = true
			}
			if len(scopes) > 0 {
				body["scopes"] = scopes
			}
			if cmd.Flags().Changed("send-resource-indicator") {
				body["send_resource_indicator"] = sendResourceID
			}
			resp, err := c.PutJSON(mcpOAuthAppPath(args[0]), body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "", "okta or custom (required)")
	cmd.Flags().StringVar(&oktaDomain, "okta-domain", "", "Okta domain, e.g. acme.okta.com (okta)")
	cmd.Flags().StringVar(&authServerID, "authorization-server-id", "default", `Okta authorization server id ("" = the org server)`)
	cmd.Flags().StringVar(&issuer, "issuer", "", "OAuth issuer URL, https (custom)")
	cmd.Flags().StringVar(&clientID, "client-id", "", "OAuth client id (required)")
	cmd.Flags().StringVar(&clientSecret, "client-secret", "", "OAuth client secret")
	cmd.Flags().BoolVar(&clearSecret, "clear-client-secret", false, "Drop the stored secret (public PKCE client)")
	cmd.Flags().StringArrayVar(&scopes, "scope", nil, "Scope to request (repeatable; default every advertised scope)")
	cmd.Flags().BoolVar(&sendResourceID, "send-resource-indicator", true, "Send the RFC 8707 resource parameter (default on, off for okta)")
	_ = cmd.MarkFlagRequired("provider")
	_ = cmd.MarkFlagRequired("client-id")
	return cmd
}

func newMcpOAuthAppDelete(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <server_id>",
		Short: "Remove the org's OAuth app; sign-in falls back to automatic registration (admin)",
		Long: `Remove the org's OAuth app. The next sign-in falls back to automatic
client registration, and existing connections show an error on their next
token refresh. Admin only.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "Pass --yes when you are sure.",
				})
				return errSilent
			}
			c, _, err := requireOrgClient(rt, "MCP OAuth apps")
			if err != nil {
				return err
			}
			resp, err := c.Delete(mcpOAuthAppPath(args[0]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deletion")
	return cmd
}

// ---------------------------------------------------------------------------
// tools personal-policy: which tools and MCP servers members may connect as
// themselves (backend/app/api/knowledge_integrations/personal_connections.py)
// ---------------------------------------------------------------------------

const personalPolicyPath = "/knowledge/personal-connection-policy"

// newPersonalPolicyCommand returns `runtm-api tools personal-policy`.
func newPersonalPolicyCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "personal-policy",
		Short: "Which tools and MCP servers members may connect as themselves",
		Long: `Every tool and MCP server allows personal connections until an admin turns
one off. Turning one off also stops existing personal connections for it from
reaching any session.`,
	}
	cmd.AddCommand(newPersonalPolicyGet(rt), newPersonalPolicySet(rt))
	return cmd
}

func newPersonalPolicyGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get",
		Short: "Show the tools and MCP servers with personal connections off",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "the personal-connection policy")
			if err != nil {
				return err
			}
			resp, err := c.Get(personalPolicyPath, nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newPersonalPolicySet(rt *Runtime) *cobra.Command {
	var disableTools, enableTools, disableMcp, enableMcp []string
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Turn personal connections off or on for a tool or MCP server (admin)",
		Long: `Turn personal connections off or back on. Admin only.

Examples:
  runtm-api tools personal-policy set --disable-tool snowflake
  runtm-api tools personal-policy set --enable-mcp <server_id>`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(disableTools)+len(enableTools)+len(disableMcp)+len(enableMcp) == 0 {
				return fmt.Errorf("pass at least one of --disable-tool, --enable-tool, --disable-mcp, --enable-mcp")
			}
			c, _, err := requireOrgClient(rt, "the personal-connection policy")
			if err != nil {
				return err
			}
			// PATCH replaces each list it is given, so read, edit, write.
			current, err := c.Get(personalPolicyPath, nil)
			if err != nil {
				return runJSON(rt, current, err)
			}
			var policy struct {
				DisabledTools      []string `json:"disabled_tools"`
				DisabledMcpServers []string `json:"disabled_mcp_servers"`
			}
			if err := json.Unmarshal(current, &policy); err != nil {
				return fmt.Errorf("decode policy: %w", err)
			}
			body := map[string]any{}
			if len(disableTools)+len(enableTools) > 0 {
				body["disabled_tools"] = editList(policy.DisabledTools, disableTools, enableTools)
			}
			if len(disableMcp)+len(enableMcp) > 0 {
				body["disabled_mcp_servers"] = editList(policy.DisabledMcpServers, disableMcp, enableMcp)
			}
			resp, err := c.PatchJSON(personalPolicyPath, body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringArrayVar(&disableTools, "disable-tool", nil, "Tool provider slug to turn personal connections off for (repeatable)")
	cmd.Flags().StringArrayVar(&enableTools, "enable-tool", nil, "Tool provider slug to turn personal connections back on for (repeatable)")
	cmd.Flags().StringArrayVar(&disableMcp, "disable-mcp", nil, "MCP server id to turn personal connections off for (repeatable)")
	cmd.Flags().StringArrayVar(&enableMcp, "enable-mcp", nil, "MCP server id to turn personal connections back on for (repeatable)")
	return cmd
}

// editList returns current plus add, minus remove, without duplicates.
func editList(current, add, remove []string) []string {
	out := []string{}
	for _, v := range append(slices.Clone(current), add...) {
		if !slices.Contains(remove, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
