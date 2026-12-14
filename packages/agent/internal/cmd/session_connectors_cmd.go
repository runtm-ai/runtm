package cmd

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// --- connectors (Root sessions) ----------------------------------------------

// newSessionConnectors is `session connectors`: the tools and MCP servers a
// Root session loads for its person, and the switch that stops Root loading one.
func newSessionConnectors(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "connectors",
		Short: "The connections Root loads for you, and switching them off",
		Long: `Root sessions load every tool and MCP server you are connected to, in the
background. These commands list them and switch one off (or back on) for
Root's next sessions. Off leaves the current session as it is; on also loads
it into the session now when its sandbox is running.

Only the session's own person sees its connectors; other sessions list none.

  runtm-api session connectors list <session_id>
  runtm-api session connectors disable <session_id> <connector_id>
  runtm-api session connectors enable <session_id> <connector_id>`,
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list <session_id>",
			Short: "List Root's connectors (GET /api/sessions/{id}/connectors)",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, _, err := rt.Client()
				if err != nil {
					return err
				}
				resp, err := c.Get("/sessions/"+url.PathEscape(args[0])+"/connectors", nil)
				return runJSON(rt, resp, err)
			},
		},
		newSessionConnectorSwitch(rt, "enable", true),
		newSessionConnectorSwitch(rt, "disable", false),
	)
	return cmd
}

func newSessionConnectorSwitch(rt *Runtime, verb string, enabled bool) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " <session_id> <connector_id>",
		Short: fmt.Sprintf("Switch a connector %s for Root (PATCH /api/sessions/{id}/connectors/{connector_id})", map[bool]string{true: "on", false: "off"}[enabled]),
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			path := "/sessions/" + url.PathEscape(args[0]) + "/connectors/" + url.PathEscape(args[1])
			resp, err := c.PatchJSON(path, map[string]any{"enabled": enabled})
			return runJSON(rt, resp, err)
		},
	}
}

// --- harness runs ------------------------------------------------------------

// harnessRunMaxTimeout is the API's cap on one harness run, in seconds.
const harnessRunMaxTimeout = 300

func newSessionHarnessRun(rt *Runtime) *cobra.Command {
	var (
		harness      string
		model        string
		skillFiles   []string
		maxToolCalls int
		timeout      int
	)
	cmd := &cobra.Command{
		Use:   "harness-run <session_id> <prompt>",
		Short: "One isolated, headless turn on the session's harness (POST /api/v0/sessions/{id}/harness-runs)",
		Long: `Runs one headless turn on the session's coding agent and prints its text
and tool calls when it ends. For code in the sandbox that needs the agent but
can't start it (its commands never see the model key). It is a fresh
conversation: the session's tabs, prompt history and agent status stay as
they are. A session's own key may only run against that session.

  runtm-api session harness-run "$RUNTM_SESSION_ID" 'Classify this ticket: ...'
  runtm-api session harness-run <session_id> 'Summarize' --skill ./triage/SKILL.md --max-tool-calls 5

--skill installs a SKILL.md for this run only (at most 5); the skill is named
after its directory.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout < 1 || timeout > harnessRunMaxTimeout {
				return fmt.Errorf("--timeout must be between 1 and %d seconds", harnessRunMaxTimeout)
			}
			if len(skillFiles) > 5 {
				return fmt.Errorf("at most 5 --skill files per run")
			}
			body := map[string]any{"prompt": args[1], "timeout_seconds": timeout}
			if harness != "" {
				body["harness"] = harness
			}
			if model != "" {
				body["model"] = model
			}
			if cmd.Flags().Changed("max-tool-calls") {
				body["max_tool_calls"] = maxToolCalls
			}
			if len(skillFiles) > 0 {
				skills := make([]map[string]any, 0, len(skillFiles))
				for _, path := range skillFiles {
					content, err := os.ReadFile(path) // #nosec G304 -- the named file is the flag's argument
					if err != nil {
						return fmt.Errorf("--skill: %w", err)
					}
					skills = append(skills, map[string]any{"name": harnessSkillName(path), "content": string(content)})
				}
				body["skills"] = skills
			}
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			// The call returns when the run ends, so wait past its own timeout.
			path := "/v0/sessions/" + url.PathEscape(args[0]) + "/harness-runs"
			resp, err := c.PostJSONWithTimeout(path, body, time.Duration(timeout+60)*time.Second)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&harness, "harness", "", "One of the session's harnesses (default: the session's own)")
	cmd.Flags().StringVar(&model, "model", "", "Model (default: the session's latest prompt's, else the harness's)")
	cmd.Flags().StringArrayVar(&skillFiles, "skill", nil, "A SKILL.md to install for this run only (repeatable, at most 5)")
	cmd.Flags().IntVar(&maxToolCalls, "max-tool-calls", 0, "End the run after this many tool calls (1-100)")
	cmd.Flags().IntVar(&timeout, "timeout", 60, "Seconds the run may take (1-300)")
	return cmd
}

// harnessSkillName names a skill after its directory (triage/SKILL.md is
// "triage"), or after the file itself when it isn't a SKILL.md.
func harnessSkillName(path string) string {
	base := filepath.Base(path)
	if strings.EqualFold(base, "SKILL.md") {
		if dir := filepath.Base(filepath.Dir(path)); dir != "." && dir != string(filepath.Separator) {
			return dir
		}
		return "skill"
	}
	return strings.TrimSuffix(base, filepath.Ext(base))
}
