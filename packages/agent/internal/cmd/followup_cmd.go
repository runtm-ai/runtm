package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/runtm-ai/runtm/packages/agent/internal/client"
	"github.com/spf13/cobra"
)

const (
	// followupNamePrefix is what makes a schedule a follow-up (see
	// NewFollowupCommand).
	followupNamePrefix = "Follow-up: "
	// followupNameNote is how much of the note the name keeps. The API allows
	// 128 characters; the name titles the run, so it stays short.
	followupNameNote = 80

	followupMinAhead   = 2 * time.Minute
	followupMaxAhead   = 30 * 24 * time.Hour
	followupMaxNote    = 500 // characters
	followupMaxPending = 10  // per roster agent
)

// NewFollowupCommand returns `runtm-api followup`: a run an agent sets for
// itself, later, to come back to a conversation.
//
// A follow-up is an ordinary one-time scheduled agent (POST
// /api/v1/scheduled-agents with run_once), with resume_session_id naming the
// conversation to wake. Nothing on the server marks it as a follow-up: `list`
// and `cancel` recognise one by run_once plus its name, which always starts
// with "Follow-up: ". Renaming one in the dashboard takes it out of
// `followup list`.
//
// The limits (how far ahead, note length, how many pending) keep an agent
// from flooding itself. They are not a security boundary: the same key can
// call the schedules API directly.
func NewFollowupCommand(rt *Runtime) *cobra.Command {
	var (
		at               string
		note             string
		agentID          string
		slackIntegration string
		slackChannel     string
		forSession       string
		fresh            bool
	)
	cmd := &cobra.Command{
		Use:     "followup --at <time> --note <text>",
		Aliases: []string{"follow-up", "followups"},
		Short:   "Come back to a conversation later: one run, set by the agent for itself",
		Long: `Set a follow-up: one run, later, as the same roster agent, with a note that
says what to check or say. Use it when something needs another look instead of
waiting or polling ("check the deploy in two hours", "ask on Friday whether
the invoice was paid").

  runtm-api followup --at 2h --note "Check that the deploy held and say so in one line"
  runtm-api followup --at 2026-07-04T16:30:00Z --note "Ask whether the invoice went out"
  runtm-api followup --at 30m --session <session_id> --note "Tell them the fix shipped"
  runtm-api followup list
  runtm-api followup cancel <id>

Inside a session (RUNTM_SESSION_ID is set) nothing else is needed. The
follow-up wakes this conversation: the note arrives as its next turn and the
reply goes where the conversation is, in its own thread. It runs as the
session's roster agent and keeps the session's visibility (one set in a
private DM stays private).

When the session has ended by then, the server starts a new run instead and
posts its result as a new message: a Slack conversation gets the same channel
or DM, an email conversation gets an email to its sender, anything else is
"Only in Runs". The output's posts_to says which. That run's prompt is the
note, plus the id of the session to read for context. --fresh asks for the new
run from the start.

--session wakes another conversation instead of this one, and takes the
agent, the visibility and the post target from that session. From inside a
session it has to be a conversation of the same roster agent.

Outside a session pass --session, or --agent-id (with --slack-integration and
--slack-channel to post the result).

Limits: between 2 minutes and 30 days ahead, a note of up to 500 characters,
and 10 pending follow-ups per agent. --at is RFC3339 or a time from now (30m,
2h, 3d); the run starts at the beginning of that minute, UTC.

A follow-up is a one-time scheduled agent named "Follow-up: <note>"; 'list'
and 'cancel' go by that name. A person's key needs sessions:write. Inside a
roster agent's session the session's own key is enough while the agent is
Proactive: it can set a follow-up that wakes one of the agent's
conversations (not --fresh), and cancel one it set. The server then decides
who the run is for and where it posts, from that conversation.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			note = strings.TrimSpace(note)
			switch {
			case at == "":
				return fmt.Errorf("--at is required: when to follow up, as RFC3339 or a time from now (30m, 2h, 3d)")
			case note == "":
				return fmt.Errorf("--note is required: what to check or say when the time comes")
			case utf8.RuneCountInString(note) > followupMaxNote:
				return fmt.Errorf("--note is limited to %d characters (this one has %d)", followupMaxNote, utf8.RuneCountInString(note))
			case (slackIntegration == "") != (slackChannel == ""):
				return fmt.Errorf("--slack-integration and --slack-channel must be passed together")
			}
			now := timeNow()
			when, err := parseWhen(at, now)
			if err != nil {
				return fmt.Errorf("--at: %w", err)
			}
			if ahead := when.Sub(now); ahead < followupMinAhead || ahead > followupMaxAhead {
				return fmt.Errorf("--at must be between 2 minutes and 30 days from now")
			}
			// The conversation the follow-up is for: --session, else the one
			// this runs in.
			sessionID := currentSessionID()
			if forSession == "" {
				forSession = sessionID
			}
			if forSession == "" && agentID == "" {
				return fmt.Errorf("outside a session pass --agent-id, the roster agent the follow-up runs as, or --session, the conversation to wake")
			}

			c, _, err := requireOrgClient(rt, "follow-ups")
			if err != nil {
				return err
			}
			// One read of that session says who to run as, who may see the
			// run, and where the conversation is. Flags win over it.
			var conversation *sessionContext
			var visibility string
			if forSession != "" {
				if conversation, err = readSessionContext(c, forSession); err != nil {
					return err
				}
				// --session reaches into another conversation: only one of
				// the agent this session runs as.
				if sessionID != "" && sessionID != forSession {
					current, err := readSessionContext(c, sessionID)
					if err != nil {
						return err
					}
					if current.AgentID != conversation.AgentID {
						return fmt.Errorf("session %s runs as a different agent than this session; a follow-up can only wake a conversation of the same roster agent", forSession)
					}
				}
				visibility = conversation.Visibility
				if agentID == "" {
					agentID = conversation.AgentID
				} else if !fresh && agentID != conversation.AgentID {
					return fmt.Errorf("--agent-id %s is not the agent of session %s, so it cannot wake that conversation; add --fresh for a new run as that agent", agentID, forSession)
				}
				if slackIntegration == "" {
					slackIntegration, slackChannel = slackTarget(conversation)
				}
			}
			if agentID == "" {
				return fmt.Errorf("session %s does not run as a roster agent; pass --agent-id for the agent the follow-up runs as", forSession)
			}

			pending, err := listFollowups(c, agentID, false)
			if err != nil {
				return err
			}
			if len(pending) >= followupMaxPending {
				return fmt.Errorf("this agent already has %d pending follow-ups, the limit; see them with `runtm-api followup list` and cancel one first", len(pending))
			}

			body := oneTimeFields(when)
			body["name"] = followupName(note)
			body["prompt"] = followupPrompt(note, forSession, sessionID)
			body["agent_id"] = agentID
			if visibility != "" {
				body["visibility"] = visibility
			}
			// Wake the conversation instead of starting a new run. The server
			// falls back to a new run when the session has ended, so the post
			// target below is sent either way.
			if forSession != "" && !fresh {
				body["resume_session_id"] = forSession
			}
			postsTo := "Only in Runs: there is no Slack or email conversation to post to, so the result is not sent anywhere"
			switch {
			case slackIntegration != "":
				body["slack_integration_id"] = slackIntegration
				body["slack_channel_id"] = slackChannel
				postsTo = "Slack channel " + slackChannel
			case conversation != nil && conversation.SourceMetadata.Type == "email":
				integration, to, err := emailTarget(c, conversation)
				if err != nil {
					postsTo = "Only in Runs: " + err.Error()
					break
				}
				body["email_integration_id"] = integration
				body["email_to"] = to
				postsTo = "Email to " + to
			}
			resp, err := c.PostJSON(scheduledAgentsPath, body)
			if err != nil {
				return err
			}
			// The created schedule, plus where its result will go.
			var created map[string]any
			if json.Unmarshal(resp, &created) != nil || created == nil {
				rt.WriteJSON(resp)
				return nil
			}
			created["posts_to"] = savedPostsTo(created, postsTo)
			rt.WriteObject(created)
			return nil
		},
	}
	cmd.Flags().StringVar(&at, "at", "", "When to follow up: RFC3339 ('2026-07-04T16:30:00Z') or from now ('30m', '2h', '3d'); 2 minutes to 30 days ahead")
	cmd.Flags().StringVar(&note, "note", "", "What to check or say when the time comes (up to 500 characters)")
	cmd.Flags().StringVar(&forSession, "session", "", "Conversation to wake, as a session id (default: the current session); from inside a session, one of the same roster agent")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "Start a new run instead of waking the conversation")
	cmd.Flags().StringVar(&agentID, "agent-id", "", "Roster agent the follow-up runs as (default: the conversation's; required outside a session without --session)")
	cmd.Flags().StringVar(&slackIntegration, "slack-integration", "", "Slack integration id to post the result as (default: the conversation's; requires --slack-channel)")
	cmd.Flags().StringVar(&slackChannel, "slack-channel", "", "Slack channel id to post the result to (default: the conversation's; requires --slack-integration)")
	cmd.AddCommand(
		newFollowupList(rt),
		newFollowupCancel(rt),
	)
	return cmd
}

// savedPostsTo says where the result goes, from the schedule the server
// saved. For an agent's own key the server takes the target from the
// conversation and ignores what was sent, so its answer is the one that
// counts. unknown is what the CLI worked out, kept when the answer does not
// carry target fields at all (an older server).
func savedPostsTo(created map[string]any, unknown string) string {
	channel, hasSlack := created["slack_channel_id"]
	to, hasEmail := created["email_to"]
	if !hasSlack && !hasEmail {
		return unknown
	}
	if s, _ := channel.(string); s != "" {
		return "Slack channel " + s
	}
	if s, _ := to.(string); s != "" {
		return "Email to " + s
	}
	if strings.HasPrefix(unknown, "Only in Runs") {
		return unknown
	}
	return "Only in Runs: the server saved no Slack or email target for this follow-up"
}

// slackTarget is the Slack integration and channel a session's conversation
// is in, or "", "" when the session did not start from Slack. The Slack
// trigger stamps both on the session's source metadata; a DM is a channel too.
func slackTarget(session *sessionContext) (integration, channel string) {
	if session.SourceMetadata.Type != "slack" {
		return "", ""
	}
	integration, _ = session.SourceMetadata.Metadata["integration_id"].(string)
	channel, _ = session.SourceMetadata.Metadata["channel"].(string)
	if integration == "" || channel == "" {
		return "", ""
	}
	return integration, channel
}

// followupName titles the schedule and its run: the prefix, then the start of
// the note on one line.
func followupName(note string) string {
	line := strings.Join(strings.Fields(note), " ")
	if runes := []rune(line); len(runes) > followupNameNote {
		line = strings.TrimSpace(string(runes[:followupNameNote])) + "..."
	}
	return followupNamePrefix + line
}

// emailTarget is the email integration and the recipient for a session that
// started from an email conversation. The email trigger stamps the inbox
// ("inbox_id") and the sender ("from": "Name <addr>" or a bare address) on
// the session's source metadata, but not the id of the email integration,
// which a schedule's email target needs: that is looked up by inbox. The
// org's masking rules run over that metadata, and a masked sender is not an
// address. The error says why there is no target.
func emailTarget(c *client.Client, session *sessionContext) (integration, to string, err error) {
	inbox, _ := session.SourceMetadata.Metadata["inbox_id"].(string)
	from, _ := session.SourceMetadata.Metadata["from"].(string)
	sender, err := mail.ParseAddress(from)
	if inbox == "" || err != nil || strings.Contains(sender.Address, " ") {
		return "", "", errors.New("the sender's address of this email conversation is not readable from the session")
	}
	raw, err := c.Get("/v1/email/integrations", nil)
	if err != nil {
		return "", "", fmt.Errorf("the email integration of this conversation could not be looked up (%v)", err)
	}
	var page struct {
		Integrations []struct {
			ID      string `json:"id"`
			InboxID string `json:"inbox_id"`
		} `json:"integrations"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return "", "", errors.New("the email integrations list could not be read")
	}
	for _, row := range page.Integrations {
		if row.InboxID == inbox && row.ID != "" {
			return row.ID, sender.Address, nil
		}
	}
	return "", "", errors.New("no email integration has the inbox of this conversation")
}

// followupPrompt is what a new run is given: the note, and the session the
// follow-up is for, so the run can read what the conversation was. setBy is
// the session the follow-up was set from, named when it is another one.
func followupPrompt(note, forSession, setBy string) string {
	switch {
	case forSession == "":
		return note
	case forSession == setBy:
		return fmt.Sprintf("%s\n\nThis is a follow-up set from session %s. If you need context, read that session first: runtm-api session history %s", note, forSession, forSession)
	}
	from := ""
	if setBy != "" {
		from = ", set from session " + setBy
	}
	return fmt.Sprintf("%s\n\nThis is a follow-up for session %s%s. If you need context, read session %s first: runtm-api session history %s", note, forSession, from, forSession, forSession)
}

// followupInfo is the part of a scheduled agent that says whether it is a
// follow-up, whose, and whether it is still to run.
type followupInfo struct {
	Name    string `json:"name"`
	AgentID string `json:"agent_id"`
	Enabled bool   `json:"enabled"`
	RunOnce bool   `json:"run_once"`
}

func (f followupInfo) isFollowup() bool {
	return f.RunOnce && strings.HasPrefix(f.Name, followupNamePrefix)
}

// listFollowups returns the org's follow-ups as the API lists them, narrowed
// to one roster agent when agentID is set and, unless all, to the pending
// ones. A one-time schedule turns itself off when it runs, so an enabled one
// is still to run.
func listFollowups(c *client.Client, agentID string, all bool) ([]json.RawMessage, error) {
	raw, err := c.Get(scheduledAgentsPath, nil)
	if err != nil {
		return nil, err
	}
	var page struct {
		Agents []json.RawMessage `json:"agents"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, fmt.Errorf("could not parse the scheduled agents list: %w", err)
	}
	followups := []json.RawMessage{}
	for _, row := range page.Agents {
		var info followupInfo
		if json.Unmarshal(row, &info) != nil || !info.isFollowup() {
			continue
		}
		if (agentID != "" && info.AgentID != agentID) || (!all && !info.Enabled) {
			continue
		}
		followups = append(followups, row)
	}
	return followups, nil
}

func newFollowupList(rt *Runtime) *cobra.Command {
	var (
		agentID string
		all     bool
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List pending follow-ups",
		Long: `Lists the follow-ups still to run, as {"followups": [...], "count": n}. Each
entry is the scheduled agent behind it: 'id' is what 'cancel' takes, 'run_at'
is when it runs, 'prompt' carries the note.

Inside a session only the current roster agent's are listed; --agent-id picks
another agent. Outside a session every agent's are listed. --all adds the ones
that already ran.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "follow-ups")
			if err != nil {
				return err
			}
			if sessionID := currentSessionID(); agentID == "" && sessionID != "" {
				session, err := readSessionContext(c, sessionID)
				if err != nil {
					return err
				}
				agentID = session.AgentID
			}
			followups, err := listFollowups(c, agentID, all)
			if err != nil {
				return err
			}
			rt.WriteObject(map[string]any{"followups": followups, "count": len(followups)})
			return nil
		},
	}
	cmd.Flags().StringVar(&agentID, "agent-id", "", "Roster agent whose follow-ups to list (default: the current session's)")
	cmd.Flags().BoolVar(&all, "all", false, "Also list follow-ups that already ran")
	return cmd
}

func newFollowupCancel(rt *Runtime) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <followup_id>",
		Short: "Cancel a follow-up (deletes its one-time schedule)",
		Long: `Cancels a follow-up by deleting the one-time schedule behind it. Get the id
from 'runtm-api followup list'. Only follow-ups can be cancelled this way; for
any other schedule use 'runtm-api scheduled-agents'.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := requireOrgClient(rt, "follow-ups")
			if err != nil {
				return err
			}
			raw, err := c.Get(scheduledAgentPath(args[0]), nil)
			if err != nil {
				return err
			}
			var info followupInfo
			if json.Unmarshal(raw, &info) != nil || !info.isFollowup() {
				return fmt.Errorf("%s is not a follow-up; use `runtm-api scheduled-agents` for other schedules", args[0])
			}
			if _, err := c.Delete(scheduledAgentPath(args[0])); err != nil {
				return err
			}
			rt.WriteObject(map[string]any{"id": args[0], "cancelled": true})
			return nil
		},
	}
}
