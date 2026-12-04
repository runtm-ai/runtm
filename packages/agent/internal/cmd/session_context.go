package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/runtm-ai/runtm/packages/agent/internal/client"
)

// sessionContext is the part of GET /api/sessions/{id} that tells a command
// where it is running: the roster agent the session runs as, who can see it,
// and the conversation it started from.
type sessionContext struct {
	ID         string `json:"id"`
	AgentID    string `json:"agent_id"`
	Visibility string `json:"visibility"`
	// SourceMetadata is the trigger that launched the session. Metadata is
	// specific to the surface: a Slack conversation carries "integration_id"
	// and "channel".
	SourceMetadata struct {
		Type     string         `json:"type"`
		Metadata map[string]any `json:"metadata"`
	} `json:"source_metadata"`
}

// currentSessionID is the session this process runs in, or "" outside one.
// Every Runtime sandbox sets RUNTM_SESSION_ID.
func currentSessionID() string {
	return strings.TrimSpace(os.Getenv("RUNTM_SESSION_ID"))
}

// readSessionContext fetches one session. refresh=false because only stored
// fields are read; there is no need to check the live sandbox.
func readSessionContext(c *client.Client, sessionID string) (*sessionContext, error) {
	raw, err := c.Get("/sessions/"+url.PathEscape(sessionID), url.Values{"refresh": []string{"false"}})
	if err != nil {
		return nil, err
	}
	var session sessionContext
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, fmt.Errorf("could not parse session %s: %w", sessionID, err)
	}
	return &session, nil
}
