package cmd

import (
	"net/url"
	"strconv"

	"github.com/spf13/cobra"
)

// addAgentExtras attaches the roster commands beyond CRUD: Root, what an agent
// is set up with, how its runs graded, a test run, and the kill switch.
//
// Routes (relative to /api):
//
//	GET   /v1/agents/runtime                               activity:read
//	GET   /v1/agents/{id}/overview                         activity:read
//	GET   /v1/agents/{id}/grades                           activity:read
//	GET   /v1/agents/{id}/tools                            activity:read
//	GET   /v1/agents/{id}/mcp-servers                      activity:read
//	PATCH /v1/agents/{id}/mcp-servers/{mcp_server_id}      context:write
//	POST  /v1/agents/{id}/runs                             sessions:write
//	POST  /v1/agents/{id}/disable, /enable                 integrations:write
func addAgentExtras(cmd *cobra.Command, rt *Runtime) {
	cmd.AddCommand(
		newAgentRuntime(rt),
		newAgentGetSub(rt, "overview", "Who owns it, its computer, and the skills, docs, instructions and guardrails its runs get"),
		newAgentGrades(rt),
		newAgentGetSub(rt, "tools", "Which tools the agent's runs get, and why (switch one on with --access-grant '{\"tools\":[...]}')"),
		newAgentMcpServers(rt),
		newAgentTestRun(rt),
		newAgentSwitch(rt, "disable", "Kill switch: refuse its launches and revoke its keys"),
		newAgentSwitch(rt, "enable", "Lift the kill switch (revoked keys are not restored)"),
	)
}

func newAgentRuntime(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "runtime",
		Short: "Root, the org's own Runtime agent (GET /api/v1/agents/runtime)",
		Long: `Root is the agent behind Home and the shared Runtime Slack app. It is not in
the roster list. It is a personal agent: it runs as the person who asks and
uses their own tool and MCP connections, in Slack channels as well as DMs.

Read by a person, it is created on first read; an agent key only reads an
existing one. Edit it with 'runtm-api agents update <id>'; it can't be
deleted or disabled.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "the Runtime agent")
			if err != nil {
				return err
			}
			resp, err := c.Get(rosterPath+"/runtime", nil)
			return runJSON(rt, resp, err)
		},
	}
}

// newAgentGetSub is a read of /v1/agents/{id}/<name>.
func newAgentGetSub(rt *Runtime, name, short string) *cobra.Command {
	return &cobra.Command{
		Use:   name + " <agent_id>",
		Short: short + " (GET /api/v1/agents/{id}/" + name + ")",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "agents")
			if err != nil {
				return err
			}
			resp, err := c.Get(rosterItemPath(args[0])+"/"+name, nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newAgentGrades(rt *Runtime) *cobra.Command {
	var (
		pageSize  int
		pageToken string
	)
	cmd := &cobra.Command{
		Use:   "grades <agent_id>",
		Short: "How its runs graded against its rubric, last 90 days (GET /api/v1/agents/{id}/grades)",
		Long: `Each run's latest grade, newest first, with whether someone agreed with it.
The first page also sums how far to trust the grades. Pass next_page_token
back as --page-token for the next page.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "agents")
			if err != nil {
				return err
			}
			q := url.Values{}
			if cmd.Flags().Changed("page-size") {
				q.Set("page_size", strconv.Itoa(pageSize))
			}
			if pageToken != "" {
				q.Set("page_token", pageToken)
			}
			resp, err := c.Get(rosterItemPath(args[0])+"/grades", q)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().IntVar(&pageSize, "page-size", 20, "Grades per page (1-100)")
	cmd.Flags().StringVar(&pageToken, "page-token", "", "next_page_token from the previous page")
	return cmd
}

func newAgentMcpServers(rt *Runtime) *cobra.Command {
	cmd := newAgentGetSub(rt, "mcp-servers", "The MCP servers on the agent's computer, and the ones you could put there")
	cmd.Use = "mcp-servers <agent_id>"
	cmd.Long = `Lists the MCP servers on the agent's computer and the ones you could add.
Putting one on or taking it off attaches it to the computer or detaches it,
so the computer rebuilds:

  runtm-api agents mcp-servers <agent_id>
  runtm-api agents mcp-servers attach <agent_id> <mcp_server_id>
  runtm-api agents mcp-servers detach <agent_id> <mcp_server_id>`
	cmd.Args = cobra.ExactArgs(1)
	cmd.AddCommand(
		newAgentMcpServerSwitch(rt, "attach", true),
		newAgentMcpServerSwitch(rt, "detach", false),
	)
	return cmd
}

func newAgentMcpServerSwitch(rt *Runtime, verb string, on bool) *cobra.Command {
	short := "Put an MCP server on the agent's computer"
	if !on {
		short = "Take an MCP server off the agent's computer"
	}
	return &cobra.Command{
		Use:   verb + " <agent_id> <mcp_server_id>",
		Short: short + " (PATCH /api/v1/agents/{id}/mcp-servers/{mcp_server_id})",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "agents")
			if err != nil {
				return err
			}
			path := rosterItemPath(args[0]) + "/mcp-servers/" + url.PathEscape(args[1])
			resp, err := c.PatchJSON(path, map[string]any{"on_computer": on})
			return runJSON(rt, resp, err)
		},
	}
}

func newAgentTestRun(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "test-run <agent_id> <message>",
		Short: "Run the agent on a sample message, as its triggers launch it (POST /api/v1/agents/{id}/runs)",
		Long: `Launches the agent the way its triggers do, on a sample message, and lists
the run with its others. Prints the new session_id; follow it with
'runtm-api session status <session_id>'.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "agents")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(rosterItemPath(args[0])+"/runs", map[string]any{"prompt": args[1]})
			return runJSON(rt, resp, err)
		},
	}
}

func newAgentSwitch(rt *Runtime, verb, short string) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " <agent_id>",
		Short: short + " (POST /api/v1/agents/{id}/" + verb + ")",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "agents")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(rosterItemPath(args[0])+"/"+verb, map[string]any{})
			return runJSON(rt, resp, err)
		},
	}
}
