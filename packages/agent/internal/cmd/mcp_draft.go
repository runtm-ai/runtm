package cmd

import (
	"net/url"
	"regexp"
	"strings"
)

// Helpers that let `runtm-api mcp create` take just a URL or a command line
// and fill in the rest (transport, name, display name). They mirror the
// dashboard's "Add MCP server" dialog (frontend/lib/mcp-draft.ts in
// runtm-cloud) so both name a server the same way.

var (
	mcpNonSlug     = regexp.MustCompile(`[^a-z0-9]+`)
	mcpVersion     = regexp.MustCompile(`@[^/@]*$`)
	mcpPrefix      = regexp.MustCompile(`^(mcp-server-|server-|mcp-)`)
	mcpSuffix      = regexp.MustCompile(`(-mcp-server|-mcp|-server)$`)
	mcpMentionsMcp = regexp.MustCompile(`(?i)mcp|server`)
	mcpSSEPath     = regexp.MustCompile(`/sse/?$`)
)

var mcpGenericHostLabels = map[string]bool{
	"www": true, "mcp": true, "api": true, "app": true, "server": true, "remote": true,
}

func mcpSlugify(s string) string {
	s = mcpNonSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	s = strings.Trim(s, "-")
	if len(s) > 128 {
		s = strings.TrimRight(s[:128], "-")
	}
	return s
}

// mcpLooksLikeURL reports whether s is an http(s) URL with a host.
func mcpLooksLikeURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// mcpTransportForURL picks sse when the path ends in /sse, else streamable http.
func mcpTransportForURL(raw string) string {
	if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && mcpSSEPath.MatchString(u.Path) {
		return "sse"
	}
	return "http"
}

// mcpNameFromURL: https://mcp.linear.app/mcp -> "linear".
func mcpNameFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	var labels []string
	for _, l := range strings.Split(u.Hostname(), ".") {
		if l != "" && !mcpGenericHostLabels[l] {
			labels = append(labels, l)
		}
	}
	if len(labels) > 1 {
		labels = labels[:len(labels)-1] // drop the TLD
	}
	if len(labels) == 0 {
		return mcpSlugify(u.Hostname())
	}
	return mcpSlugify(labels[len(labels)-1])
}

// mcpNameFromCommand: npx -y @modelcontextprotocol/server-filesystem -> "filesystem".
func mcpNameFromCommand(command string, args []string) string {
	var positional []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "/") {
			positional = append(positional, a)
		}
	}
	pkg := command
	if len(positional) > 0 {
		pkg = positional[0]
	}
	for _, a := range positional {
		if mcpMentionsMcp.MatchString(a) {
			pkg = a
			break
		}
	}
	pkg = mcpVersion.ReplaceAllString(pkg, "")
	if i := strings.LastIndex(pkg, "/"); i >= 0 {
		pkg = pkg[i+1:]
	}
	pkg = mcpSuffix.ReplaceAllString(mcpPrefix.ReplaceAllString(pkg, ""), "")
	return mcpSlugify(pkg)
}

// mcpTitle: "google-drive" -> "Google Drive".
func mcpTitle(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '-' })
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}
