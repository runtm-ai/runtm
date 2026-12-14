package cmd

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// NewScheduledAgentsCommand returns `runtm-api scheduled-agents` — cron-driven
// agents, the automation primitive.
//
// Distinct from `runtm-api agents`, which manages Slack/GitHub integration
// agents that fire on an *event*. These fire on a *schedule*.
//
// Routes (all org-scoped, under /api/v1/scheduled-agents):
//
//	GET    ""                sessions:read    (list)
//	GET    "/{id}"           sessions:read    (get)
//	POST   ""                schedules:write  (create, admin)
//	PATCH  "/{id}"           schedules:write  (update, admin)
//	POST   "/{id}:run"       sessions:write   (run now, admin: it starts a session)
//	DELETE "/{id}"           schedules:write  (delete, admin)
//
// sessions:write still passes where schedules:write is asked for. A roster
// agent's own session key has schedules:write; on that key it reaches only a
// one-time schedule that wakes one of the agent's conversations (a follow-up),
// cancelling one, and re-timing a Proactive agent's check-in.
//
// `run-now` exists so a schedule can be validated on demand: it executes the
// identical path the cron tick takes, so a bad template or missing Slack
// target fails in front of you instead of silently at the scheduled hour.
func NewScheduledAgentsCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "scheduled-agents",
		Aliases: []string{"scheduled-agent", "schedules", "cron"},
		Short:   "Cron-driven agents: run a prompt on a schedule",
		Long: `Manage agents that launch a session and run a prompt on a cron schedule.

Each agent pairs a 5-field UTC cron with a prompt, an optional org template,
and an optional Slack channel to post the result to. Enabling one creates the
schedule; disabling removes it.

Always validate with 'run-now' before enabling. It runs the same code path the
scheduled tick does — same template resolution, same Slack target — so a
misconfiguration surfaces immediately rather than at 11am in a shared channel.
Disabled agents can be run this way too, which is the recommended order:
create disabled, run-now, then enable.

Cron is 5 fields in UTC (minute hour day-of-month month day-of-week). 11am
Pacific is '0 18 * * *' in winter and '0 17 * * *' during daylight time --
there is no per-agent time zone, so pick the one that matches now and revisit
at the DST boundary.

Org-scoped: requires an org-scoped API key. Writes (create/update/delete/
run-now) need admin or owner role.

See https://docs.runtm.com/cloud-api/scheduled-agents for the full schemas.`,
	}
	cmd.AddCommand(
		newScheduledAgentList(rt),
		newScheduledAgentGet(rt),
		newScheduledAgentCreate(rt),
		newScheduledAgentUpdate(rt),
		newScheduledAgentRunNow(rt),
		newScheduledAgentDelete(rt),
	)
	return cmd
}

// timeNow is the clock relative times resolve from; tests pin it.
var timeNow = time.Now

const scheduledAgentsPath = "/v1/scheduled-agents"

func scheduledAgentPath(id string) string {
	return scheduledAgentsPath + "/" + url.PathEscape(id)
}

// --- list / get -----------------------------------------------------------

func newScheduledAgentList(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List scheduled agents (GET /api/v1/scheduled-agents)",
		Long: `Lists every scheduled agent in the org. Each entry carries 'next_run_at'
(the next UTC fire time, null when disabled) alongside 'last_run_at' and
'last_session_id', so you can tell at a glance whether a schedule is live and
when it last did anything.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "scheduled agents")
			if err != nil {
				return err
			}
			resp, err := c.Get(scheduledAgentsPath, nil)
			return runJSON(rt, resp, err)
		},
	}
}

func newScheduledAgentGet(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "get <agent_id>",
		Short: "Get one scheduled agent (GET /api/v1/scheduled-agents/{id})",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "scheduled agents")
			if err != nil {
				return err
			}
			resp, err := c.Get(scheduledAgentPath(args[0]), nil)
			return runJSON(rt, resp, err)
		},
	}
}

// --- create / update ------------------------------------------------------

// scheduledAgentFlags is the shared flag set for create and update. Update
// only sends the flags that were explicitly passed, so a partial edit never
// clobbers fields it didn't mention.
type scheduledAgentFlags struct {
	name             string
	cron             string
	prompt           string
	template         string
	agent            string
	agentID          string
	clearAgentID     bool
	model            string
	enabled          bool
	disabled         bool
	slackIntegration string
	slackChannel     string
	runAt            string
	visibility       string
	resumeSession    string
}

func (f *scheduledAgentFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.name, "name", "", "Display name")
	cmd.Flags().StringVar(&f.cron, "cron", "", "5-field UTC cron, e.g. '0 18 * * 1' (Mondays 10am PT in winter, 11am in summer)")
	cmd.Flags().StringVar(&f.runAt, "run-at", "", "Run once at this time instead of on a cron: RFC3339 ('2026-07-04T16:30:00Z') or from now ('30m', '2h', '3d')")
	cmd.Flags().StringVar(&f.visibility, "visibility", "", "Who sees the sessions each run launches: private (the owner, the default) or team")
	cmd.Flags().StringVar(&f.resumeSession, "resume-session", "", "Session id of a conversation of the same roster agent to wake with the prompt, instead of starting a new session; a new one starts when that session has ended")
	cmd.Flags().StringVar(&f.prompt, "prompt", "", "Prompt run on every tick")
	cmd.Flags().StringVar(&f.template, "template", "", "Org template id the session launches from")
	cmd.Flags().StringVar(&f.agent, "agent", "", "Coding agent (claude-code, codex, …)")
	cmd.Flags().StringVar(&f.agentID, "agent-id", "", "Roster agent the schedule runs as: its template, harness and instructions apply, and the model set on its triggers (see 'runtm-api agents list')")
	cmd.Flags().StringVar(&f.model, "model", "", "Model for the launched session ("+modelChoices+"); defaults to the model set on the linked agent's triggers")
	cmd.Flags().BoolVar(&f.enabled, "enabled", false, "Create/enable the schedule")
	cmd.Flags().BoolVar(&f.disabled, "disabled", false, "Turn the schedule off (keeps the agent)")
	cmd.Flags().StringVar(&f.slackIntegration, "slack-integration", "", "Slack integration id to post results as (requires --slack-channel)")
	cmd.Flags().StringVar(&f.slackChannel, "slack-channel", "", "Slack channel id to post results to (requires --slack-integration)")
}

// body collects the flags the user actually set. When onlyChanged is true
// (update) untouched flags are omitted entirely.
func (f *scheduledAgentFlags) body(cmd *cobra.Command, onlyChanged bool) (map[string]any, error) {
	if cmd.Flags().Changed("enabled") && cmd.Flags().Changed("disabled") {
		return nil, fmt.Errorf("--enabled and --disabled are mutually exclusive")
	}
	// The Slack integration and channel travel together; the API rejects one
	// without the other, so catch it here with a clearer message.
	if cmd.Flags().Changed("slack-integration") != cmd.Flags().Changed("slack-channel") {
		return nil, fmt.Errorf("--slack-integration and --slack-channel must be passed together")
	}

	body := map[string]any{}
	set := func(flag, key string, value any) {
		if !onlyChanged || cmd.Flags().Changed(flag) {
			body[key] = value
		}
	}
	set("name", "name", f.name)
	set("cron", "cron", f.cron)
	set("prompt", "prompt", f.prompt)

	if cmd.Flags().Changed("template") {
		body["org_template_id"] = f.template
	}
	if cmd.Flags().Changed("agent") {
		body["agent"] = f.agent
	}
	if cmd.Flags().Changed("agent-id") {
		if f.clearAgentID {
			return nil, fmt.Errorf("--agent-id and --clear-agent-id are mutually exclusive")
		}
		if cmd.Flags().Changed("template") {
			return nil, fmt.Errorf("--template doesn't apply with --agent-id: the schedule launches from the agent's template")
		}
		body["agent_id"] = f.agentID
	}
	if f.clearAgentID {
		body["agent_id"] = nil
	}
	if cmd.Flags().Changed("model") {
		body["model"] = f.model
	}
	if cmd.Flags().Changed("enabled") {
		body["enabled"] = f.enabled
	}
	if cmd.Flags().Changed("disabled") {
		body["enabled"] = !f.disabled
	}
	if cmd.Flags().Changed("slack-integration") {
		body["slack_integration_id"] = f.slackIntegration
		body["slack_channel_id"] = f.slackChannel
	}
	if cmd.Flags().Changed("run-at") {
		if cmd.Flags().Changed("cron") {
			return nil, fmt.Errorf("--cron and --run-at are mutually exclusive: --run-at runs once, --cron repeats")
		}
		at, err := parseWhen(f.runAt, timeNow())
		if err != nil {
			return nil, fmt.Errorf("--run-at: %w", err)
		}
		for key, value := range oneTimeFields(at) {
			body[key] = value
		}
	}
	if cmd.Flags().Changed("visibility") {
		if f.visibility != "private" && f.visibility != "team" {
			return nil, fmt.Errorf("--visibility must be private or team")
		}
		body["visibility"] = f.visibility
	}
	if cmd.Flags().Changed("resume-session") {
		if f.resumeSession == "" {
			return nil, fmt.Errorf("--resume-session needs a session id")
		}
		body["resume_session_id"] = f.resumeSession
	}
	return body, nil
}

// parseWhen reads a point in time: RFC3339, or a whole number of minutes,
// hours or days from now ("30m", "2h", "3d").
func parseWhen(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if at, err := time.Parse(time.RFC3339, s); err == nil {
		return at.UTC(), nil
	}
	if len(s) > 1 {
		unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[s[len(s)-1]]
		n, err := strconv.Atoi(s[:len(s)-1])
		// The upper bound keeps the multiplication from overflowing.
		if unit > 0 && err == nil && n > 0 && time.Duration(n) <= math.MaxInt64/unit {
			return now.Add(time.Duration(n) * unit).UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time: use RFC3339 (2026-07-04T16:30:00Z) or a time from now (30m, 2h, 3d)", s)
}

// oneTimeFields is what makes a schedule run once, at `at`. The API still
// requires a cron, so it is pinned to that UTC minute ("m h D M *"), the same
// one the server derives from run_at. A schedule fires at the start of a
// minute, so a time inside one is rounded up: it never runs sooner than asked.
func oneTimeFields(at time.Time) map[string]any {
	at = at.UTC()
	if minute := at.Truncate(time.Minute); !minute.Equal(at) {
		at = minute.Add(time.Minute)
	}
	return map[string]any{
		"run_once": true,
		"run_at":   at.Format(time.RFC3339),
		"cron":     fmt.Sprintf("%d %d %d %d *", at.Minute(), at.Hour(), at.Day(), int(at.Month())),
	}
}

func newScheduledAgentCreate(rt *Runtime) *cobra.Command {
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a scheduled agent (POST /api/v1/scheduled-agents)",
		Long: `Create a cron-driven agent. --prompt and --cron (or --run-at) are required,
and --name with --cron. A one-time run is named after its prompt unless
--name says otherwise.

Agents are created enabled unless you pass --disabled. The safer order is to
create disabled, verify with 'run-now', then enable:

  runtm-api scheduled-agents create --name weekly-outbound --disabled \
    --cron '0 18 * * 1' --template <template_id> \
    --prompt 'Build this week's outbound lists and post them for approval'
  runtm-api scheduled-agents run-now <id>          # same path the tick takes
  runtm-api scheduled-agents update <id> --enabled

Pass --agent-id to run as a roster agent: each run launches with the agent's
template, harness and instructions, and the model set on its triggers unless
--model names one.

Pass --run-at instead of --cron for a schedule that runs once and turns itself
off: an RFC3339 time, or a time from now (30m, 2h, 3d). It runs at the start
of that minute, UTC.

  runtm-api scheduled-agents create --name launch-check --run-at 2h \
    --agent-id <roster_agent_id> --prompt 'Check how the launch went'

Pass --visibility team for runs every org member can see (default: private).

Pass --resume-session with --agent-id to wake a conversation of that agent
instead of starting a new session: the prompt arrives as its next turn and the
reply goes in that conversation. A new session starts when it has ended.

A follow-up is the two together: one run, later, in a conversation. Inside a
session, RUNTM_SESSION_ID is the conversation you are in:

  runtm-api scheduled-agents create --run-at 2h \
    --resume-session "$RUNTM_SESSION_ID" \
    --prompt 'Check that the deploy held and say so in one line'
  runtm-api scheduled-agents list                # the ones still to run
  runtm-api scheduled-agents delete <id> --yes   # cancel one

From a roster agent's own session key that is all a follow-up needs: the
server takes who it runs for, who can see it and where it posts from the
conversation, and allows 10 pending, 30 days ahead.

Pass --slack-integration and --slack-channel together to post each run's
result to a channel. Requires admin or owner role.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.prompt == "" || (f.cron == "" && f.runAt == "") {
				return fmt.Errorf("--prompt and --cron (or --run-at for a one-time run) are required")
			}
			if f.name == "" {
				if f.runAt == "" {
					return fmt.Errorf("--name is required with --cron: it is how a repeating schedule is found later")
				}
				f.name = promptName(f.prompt)
			}
			body, err := f.body(cmd, false)
			if err != nil {
				return err
			}
			// Omit optional fields the user never set so the server defaults
			// apply (agent defaults to claude-code, model to the org default).
			for _, key := range []string{"org_template_id", "agent", "agent_id", "model"} {
				if v, ok := body[key]; ok && v == "" {
					delete(body, key)
				}
			}
			c, _, err := requireOrgClient(rt, "scheduled agents")
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(scheduledAgentsPath, body)
			if err == nil {
				if id, woken := wakesItsConversation(resp, body); !woken {
					// Take it back: saved as it is, it would start a new run.
					if id == "" {
						return errCannotWake("the schedule it saved instead could not be identified. Check: runtm-api scheduled-agents list")
					}
					if _, delErr := c.Delete(scheduledAgentPath(id)); delErr != nil {
						return errCannotWake(fmt.Sprintf("schedule %s was saved instead and could not be removed (%v): it will start a NEW run at its time. Remove it: runtm-api scheduled-agents delete %s --yes", id, delErr, id))
					}
					return errCannotWake("nothing was scheduled")
				}
			}
			return runJSON(rt, resp, err)
		},
	}
	f.register(cmd)
	_ = cmd.MarkFlagRequired("prompt")
	return cmd
}

// wakesItsConversation reports whether the server stored the conversation a
// schedule was asked to wake, and the schedule's id. True when none was asked
// for.
//
// Every sandbox updates this CLI on its own, so it can be newer than the
// server it talks to. A server from before conversations could be woken
// ignores resume_session_id and saves a schedule that starts a NEW run: a
// reminder would never reach the conversation it was promised in.
func wakesItsConversation(resp []byte, body map[string]any) (id string, woken bool) {
	want, asked := body["resume_session_id"].(string)
	if !asked {
		return "", true
	}
	var saved struct {
		ID              string `json:"id"`
		ResumeSessionID string `json:"resume_session_id"`
	}
	if err := json.Unmarshal(resp, &saved); err != nil {
		return "", false
	}
	return saved.ID, sameID(saved.ResumeSessionID, want)
}

// sameID compares two ids whatever form they were typed in: the server answers
// in its own (lower case, hyphenated).
func sameID(a, b string) bool {
	form := func(id string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(id), "-", ""))
	}
	return form(a) != "" && form(a) == form(b)
}

func errCannotWake(outcome string) error {
	return fmt.Errorf("this Runtime server did not accept --resume-session (it is older than this CLI and cannot wake a conversation yet), so %s. Tell the person you cannot come back to this conversation on your own yet", outcome)
}

// promptName names a one-time schedule after its prompt: the first line with
// text, cut to 60 characters. One run needs no name of its own to be found.
func promptName(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if runes := []rune(line); len(runes) > 60 {
				line = string(runes[:60])
			}
			return line
		}
	}
	return ""
}

func newScheduledAgentUpdate(rt *Runtime) *cobra.Command {
	f := &scheduledAgentFlags{}
	cmd := &cobra.Command{
		Use:   "update <agent_id>",
		Short: "Update a scheduled agent (PATCH /api/v1/scheduled-agents/{id})",
		Long: `Update a scheduled agent. Only the flags you pass are changed.

  runtm-api scheduled-agents update <id> --enabled
  runtm-api scheduled-agents update <id> --cron '0 17 * * 1'   # DST shift
  runtm-api scheduled-agents update <id> --disabled            # stop the schedule
  runtm-api scheduled-agents update <id> --agent-id <roster_agent_id>
  runtm-api scheduled-agents update <id> --run-at 3d           # run once, 3 days from now

Requires admin or owner role.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := f.body(cmd, true)
			if err != nil {
				return err
			}
			if len(body) == 0 {
				return fmt.Errorf("pass at least one field to update (--name, --cron, --run-at, --prompt, --template, --agent, --agent-id/--clear-agent-id, --model, --enabled/--disabled, --visibility, --resume-session, --slack-integration + --slack-channel)")
			}
			c, _, err := requireOrgClient(rt, "scheduled agents")
			if err != nil {
				return err
			}
			resp, err := c.PatchJSON(scheduledAgentPath(args[0]), body)
			if err == nil {
				if _, woken := wakesItsConversation(resp, body); !woken {
					return errCannotWake("the schedule still starts a new run")
				}
			}
			return runJSON(rt, resp, err)
		},
	}
	f.register(cmd)
	cmd.Flags().BoolVar(&f.clearAgentID, "clear-agent-id", false, "Stop running as a roster agent (back to --template and --agent)")
	return cmd
}

// --- run-now --------------------------------------------------------------

func newScheduledAgentRunNow(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:     "run-now <agent_id>",
		Aliases: []string{"run", "trigger"},
		Short:   "Fire one run immediately (POST /api/v1/scheduled-agents/{id}:run)",
		Long: `Run the agent now instead of waiting for the next tick.

This is the same code path Cloud Scheduler triggers — same template lookup,
same Slack target, same orchestrator call — so it is the way to prove a
schedule works before trusting it. Disabled agents run too, which is what
makes it useful for validating an agent before enabling it.

Returns the launched session_id. Follow the run with:
  runtm-api session get <session_id>
  runtm-api session history <session_id>

A run costs compute and can post to a shared channel, so this requires admin
or owner role.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "scheduled agents")
			if err != nil {
				return err
			}
			// Custom method (AIP-136): the colon suffix distinguishes an action
			// from the resource itself.
			resp, err := c.PostJSON(scheduledAgentPath(args[0])+":run", map[string]any{})
			return runJSON(rt, resp, err)
		},
	}
}

// --- delete ---------------------------------------------------------------

func newScheduledAgentDelete(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <agent_id>",
		Short: "Delete a scheduled agent (DELETE /api/v1/scheduled-agents/{id})",
		Long: `Permanently delete the agent and its schedule. To stop a schedule while
keeping the agent, use 'update <id> --disabled' instead.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "To stop the schedule without deleting, run `scheduled-agents update <id> --disabled`.",
				})
				return errSilent
			}
			c, _, err := requireOrgClient(rt, "scheduled agents")
			if err != nil {
				return err
			}
			resp, err := c.Delete(scheduledAgentPath(args[0]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deletion")
	return cmd
}
