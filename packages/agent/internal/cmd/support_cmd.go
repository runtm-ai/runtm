package cmd

import (
	"fmt"
	"net/url"

	"github.com/spf13/cobra"
)

// NewSupportCommand returns `runtm-api support` for filing and following
// support tickets with the Runtime team.
//
// Routes (any API key; tickets belong to the key's user and org):
//
//	GET    /api/v1/support/tickets                    list (newest first, no bodies)
//	POST   /api/v1/support/tickets                    create
//	GET    /api/v1/support/tickets/{id}               get, with 4 comments a page
//	PATCH  /api/v1/support/tickets/{id}               update title/body/status
//	DELETE /api/v1/support/tickets/{id}               delete, with its comments
//	POST   /api/v1/support/tickets/{id}/comments      comment
func NewSupportCommand(rt *Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "support",
		Short: "File and follow support tickets with the Runtime team",
	}
	tickets := &cobra.Command{
		Use:     "tickets",
		Aliases: []string{"ticket"},
		Short:   "Your support tickets and their comment threads",
		Long: `Tickets you file are visible to you and to Runtime staff, who reply in the
comment thread. Writes (create, update, delete, comment) are limited to 10 an hour.

  runtm-api support tickets create --title "Slack trigger not firing" --body "..."
  runtm-api support tickets get <ticket_id>
  runtm-api support tickets comment <ticket_id> --body "Still happening"
  runtm-api support tickets update <ticket_id> --status closed`,
	}
	tickets.AddCommand(
		newSupportTicketsList(rt),
		newSupportTicketsGet(rt),
		newSupportTicketsCreate(rt),
		newSupportTicketsUpdate(rt),
		newSupportTicketsDelete(rt),
		newSupportTicketsComment(rt),
	)
	cmd.AddCommand(tickets)
	return cmd
}

const supportTicketsPath = "/v1/support/tickets"

func supportTicketPath(id string) string {
	return supportTicketsPath + "/" + url.PathEscape(id)
}

func pageTokenQuery(token string) url.Values {
	if token == "" {
		return nil
	}
	return url.Values{"page_token": {token}}
}

func newSupportTicketsList(rt *Runtime) *cobra.Command {
	var pageToken string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your tickets, newest first, 25 a page (GET /api/v1/support/tickets)",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.Get(supportTicketsPath, pageTokenQuery(pageToken))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&pageToken, "page-token", "", "next_page_token from the previous page")
	return cmd
}

func newSupportTicketsGet(rt *Runtime) *cobra.Command {
	var pageToken string
	cmd := &cobra.Command{
		Use:   "get <ticket_id>",
		Short: "A ticket and its comments, oldest first, 4 a page",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.Get(supportTicketPath(args[0]), pageTokenQuery(pageToken))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&pageToken, "page-token", "", "next_page_token for the next page of comments")
	return cmd
}

func newSupportTicketsCreate(rt *Runtime) *cobra.Command {
	var title, body string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "File a ticket (POST /api/v1/support/tickets)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if title == "" || body == "" {
				return fmt.Errorf("--title and --body are required")
			}
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(supportTicketsPath, map[string]any{"title": title, "body": body})
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "Ticket title, up to 200 characters (required)")
	cmd.Flags().StringVar(&body, "body", "", "What happened, up to 4000 characters (required)")
	return cmd
}

func newSupportTicketsUpdate(rt *Runtime) *cobra.Command {
	var title, body, status string
	cmd := &cobra.Command{
		Use:   "update <ticket_id>",
		Short: "Edit a ticket, or close/reopen it with --status",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			patch := map[string]any{}
			if cmd.Flags().Changed("title") {
				patch["title"] = title
			}
			if cmd.Flags().Changed("body") {
				patch["body"] = body
			}
			if cmd.Flags().Changed("status") {
				if status != "open" && status != "closed" {
					return fmt.Errorf("--status must be open or closed")
				}
				patch["status"] = status
			}
			if len(patch) == 0 {
				return fmt.Errorf("nothing to update: pass --title, --body or --status")
			}
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.PatchJSON(supportTicketPath(args[0]), patch)
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "New title")
	cmd.Flags().StringVar(&body, "body", "", "New description")
	cmd.Flags().StringVar(&status, "status", "", "open or closed")
	return cmd
}

func newSupportTicketsDelete(rt *Runtime) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <ticket_id>",
		Short: "Delete a ticket and its comments",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				rt.WriteObject(map[string]any{
					"error": "Destructive operation requires --yes to confirm.",
					"hint":  "To keep the history, close it instead: support tickets update <id> --status closed.",
				})
				return errSilent
			}
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.Delete(supportTicketPath(args[0]))
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deletion")
	return cmd
}

func newSupportTicketsComment(rt *Runtime) *cobra.Command {
	var body string
	cmd := &cobra.Command{
		Use:   "comment <ticket_id>",
		Short: "Add a comment to a ticket's thread",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if body == "" {
				return fmt.Errorf("--body is required")
			}
			c, _, err := rt.Client()
			if err != nil {
				return err
			}
			resp, err := c.PostJSON(supportTicketPath(args[0])+"/comments", map[string]any{"body": body})
			return runJSON(rt, resp, err)
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "Comment, up to 4000 characters (required)")
	return cmd
}
