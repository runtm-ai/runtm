package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

// newToolsExtraCommands returns the tools verbs beyond CRUD, attached to
// `runtm-api tools`.
//
// Routes:
//
//	GET  /api/knowledge/catalog                       integrations:read
//	POST /api/knowledge/integrations/{id}:rotate      integrations:write (admin, or your own personal tool)
//	POST /api/knowledge/integrations/{id}:test        integrations:read
func newToolsExtraCommands(rt *Runtime) []*cobra.Command {
	return []*cobra.Command{
		newToolCatalog(rt),
		newToolRotate(rt),
		newToolTest(rt),
	}
}

func newToolCatalog(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "catalog",
		Short: "Every provider a tool can connect to, with its auth methods and fields",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.Get("/knowledge/catalog", nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newToolRotate(rt *Runtime) *cobra.Command {
	var authMethod, credentialsJSON string
	cmd := &cobra.Command{
		Use:   "rotate <tool_id>",
		Short: "Replace a tool's credentials, optionally switching its static auth method",
		Long: `Replaces the stored credentials in place, so sessions and agents that use
the tool keep working. Members can rotate their own personal tools; org and
agent tools need an org admin. OAuth tools are reconnected in the dashboard.

  runtm-api tools rotate <tool_id> --auth-method api_key --credentials '{"api_key":"..."}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if authMethod == "" || credentialsJSON == "" {
				return fmt.Errorf("--auth-method and --credentials are required")
			}
			creds, err := parseJSONObject(credentialsJSON)
			if err != nil {
				return fmt.Errorf("--credentials: %w", err)
			}
			c, _, err := requireOrgClient(rt, "tools")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(integrationPath(args[0])+":rotate", map[string]any{
				"auth_method": authMethod,
				"credentials": creds,
			})
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&authMethod, "auth-method", "", "Static auth method (see `tools catalog`) (required)")
	cmd.Flags().StringVar(&credentialsJSON, "credentials", "", "New credentials as a JSON object (required)")
	return cmd
}

func newToolTest(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "test <tool_id>",
		Short: "Check a tool's credentials against the provider (ok + detail)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "tools")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(integrationPath(args[0])+":test", map[string]any{})
			return runJSON(rt, resp, err)
		},
	}
}
