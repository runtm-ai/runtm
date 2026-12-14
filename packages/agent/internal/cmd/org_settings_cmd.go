package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

// NewEvalSettingsCommand returns `runtm-api eval-settings`: how the org's
// agents' runs are graded.
//
// Routes:
//
//	GET   /api/v1/eval-settings     activity:read      (any member; personal keys read the defaults)
//	PATCH /api/v1/eval-settings     integrations:write (org admin)
func NewEvalSettingsCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval-settings",
		Short: "How every agent's runs are graded (grader model, sampling, step reading)",
		Long: `One setting per org. Members read it; org admins change it, and changes
apply from the next grade on. Grades are billed to the org's shared Claude key
(grading_key); with no key, nothing is graded.

  runtm-api eval-settings get
  runtm-api eval-settings set --grader sonnet --sampling all --read-steps`,
	}
	cmd.AddCommand(newEvalSettingsGet(rt), newEvalSettingsSet(rt))
	return cmd
}

const evalSettingsPath = "/v1/eval-settings"

func newEvalSettingsGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get",
		Short: "Show the org's eval settings",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.Get(evalSettingsPath, nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newEvalSettingsSet(rt *Runtime) *cobra.Command {
	var (
		grader, sampling string
		readSteps        bool
	)
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Change the org's eval settings (org admin); only the flags you pass are sent",
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if cmd.Flags().Changed("grader") {
				if grader != "haiku" && grader != "sonnet" {
					return fmt.Errorf("--grader must be haiku or sonnet")
				}
				body["grader"] = grader
			}
			if cmd.Flags().Changed("sampling") {
				if sampling != "all" && sampling != "sample" {
					return fmt.Errorf("--sampling must be all or sample")
				}
				body["sampling"] = sampling
			}
			if cmd.Flags().Changed("read-steps") {
				body["read_steps"] = readSteps
			}
			if len(body) == 0 {
				return fmt.Errorf("nothing to update: pass --grader, --sampling or --read-steps")
			}
			c, _, err := requireOrgClient(rt, "eval settings")
			if err != nil {
				return err
			}
			resp, err := c.PatchJSON(evalSettingsPath, body)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&grader, "grader", "", "Grader model: haiku or sonnet")
	cmd.Flags().StringVar(&sampling, "sampling", "", "all (grade every run) or sample (the first runs, then every Nth)")
	cmd.Flags().BoolVar(&readSteps, "read-steps", false, "Let the grader read each run's tool calls and results (--read-steps=false to stop)")
	return cmd
}

// NewSessionRetentionCommand returns `runtm-api session-retention`: how long
// the org keeps its sessions' transcripts and snapshots.
//
// Routes:
//
//	GET   /api/v1/session-retention        context:read   (any member)
//	PATCH /api/v1/session-retention        context:write  (org admin)
//	POST  /api/v1/session-retention/runs   context:write  (org admin; 202, one run per org at a time)
func NewSessionRetentionCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "session-retention",
		Aliases: []string{"retention"},
		Short:   "How long the org keeps session transcripts and snapshots",
		Long: `Sessions' transcripts and snapshots are deleted a number of days after the
session was created: 180 unless an org admin sets the org's own value (1-1095).
The purge runs daily; 'run' starts it now for your org.

  runtm-api session-retention get
  runtm-api session-retention set --days 30
  runtm-api session-retention set --default
  runtm-api session-retention run --yes`,
	}
	cmd.AddCommand(newSessionRetentionGet(rt), newSessionRetentionSet(rt), newSessionRetentionRun(rt))
	return cmd
}

const sessionRetentionPath = "/v1/session-retention"

func newSessionRetentionGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get",
		Short: "Show the org's retention and how many sessions are past it",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.Get(sessionRetentionPath, nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newSessionRetentionSet(rt *Runtime) *cobra.Command {
	var (
		days       int
		useDefault bool
	)
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Set the org's retention in days, or go back to the default (org admin)",
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed("days")
			if changed == useDefault {
				return fmt.Errorf("pass exactly one of --days or --default")
			}
			var value any // null = back to the default
			if changed {
				if days < 1 || days > 1095 {
					return fmt.Errorf("--days must be between 1 and 1095, got %d", days)
				}
				value = days
			}
			c, _, err := requireOrgClient(rt, "session retention")
			if err != nil {
				return err
			}
			resp, err := c.PatchJSON(sessionRetentionPath, map[string]any{"retention_days": value})
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().IntVar(&days, "days", 0, "Days after creation before a session's data is deleted (1-1095)")
	cmd.Flags().BoolVar(&useDefault, "default", false, "Go back to the default (180 days)")
	return cmd
}

func newSessionRetentionRun(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Purge sessions past retention now instead of at the daily run (org admin)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "Run `runtm-api session-retention get` first: expired_sessions is how many this deletes.",
				})
				return errSilent
			}
			c, _, err := requireOrgClient(rt, "session retention")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(sessionRetentionPath+"/runs", map[string]any{})
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm the purge")
	return cmd
}
