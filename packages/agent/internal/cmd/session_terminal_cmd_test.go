package cmd

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/runtm-ai/runtm/packages/agent/internal/auth"
	"github.com/runtm-ai/runtm/packages/agent/internal/client"
)

func TestDialTerminalIdentifiesCLIOnBothRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for header, want := range map[string]string{
			"Authorization":     "Bearer test-key",
			"X-Organization-Id": "org_123",
			"X-Runtm-Client":    "runtm-api",
		} {
			if got := r.Header.Get(header); got != want {
				t.Errorf("%s: %s = %q, want %q", r.URL.Path, header, got, want)
			}
		}
		switch r.URL.Path {
		case "/sessions/sess-1/ws-token":
			w.Write([]byte(`{"token":"test-token"}`))
		case "/sessions/sess-1/terminal":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			conn.CloseNow()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	creds := &auth.Credentials{APIURL: srv.URL, APIKey: "test-key", OrganizationID: "org_123"}
	conn, err := dialTerminal(t.Context(), client.New(creds), creds, "sess-1", "cli", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	conn.CloseNow()
}

func TestTerminalWSURL(t *testing.T) {
	cases := []struct {
		name       string
		apiURL     string
		wantScheme string
		wantPath   string
	}{
		{"local http", "http://localhost:8081/api", "ws", "/api/sessions/sess-1/terminal"},
		{"prod https proxy", "https://app.runtm.com/api/cloud", "wss", "/api/cloud/sessions/sess-1/terminal"},
		{"trailing slash", "http://localhost:8081/api/", "ws", "/api/sessions/sess-1/terminal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := terminalWSURL(tc.apiURL, "sess-1", "tok123", "cli", 120, 40)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatalf("result not a valid url: %v", err)
			}
			if u.Scheme != tc.wantScheme {
				t.Errorf("scheme = %q, want %q", u.Scheme, tc.wantScheme)
			}
			if u.Path != tc.wantPath {
				t.Errorf("path = %q, want %q", u.Path, tc.wantPath)
			}
			q := u.Query()
			if q.Get("token") != "tok123" {
				t.Errorf("token = %q, want tok123", q.Get("token"))
			}
			if q.Get("cols") != "120" || q.Get("rows") != "40" {
				t.Errorf("size = %sx%s, want 120x40", q.Get("cols"), q.Get("rows"))
			}
			if q.Get("terminal") != "cli" {
				t.Errorf("terminal = %q, want cli", q.Get("terminal"))
			}
		})
	}
}

func TestTerminalWSURL_BadScheme(t *testing.T) {
	if _, err := terminalWSURL("ftp://nope/api", "s", "t", "cli", 80, 24); err == nil {
		t.Fatal("expected error for unsupported scheme")
	}
}

func TestFindExecStart(t *testing.T) {
	// The PTY echoes the literal command (with $$), then the shell prints the
	// resolved marker with the real pid. We must lock onto the printed one.
	buf := []byte("printf '__RUNTM_%d_S\\n' \"$$\"; ls\r\n__RUNTM_4242_S\r\nfile-a\r\n")
	pid, rest, ok := findExecStart(buf)
	if !ok {
		t.Fatal("expected start marker to be found")
	}
	if pid != "4242" {
		t.Errorf("pid = %q, want 4242", pid)
	}
	if got := string(rest); got != "file-a\r\n" {
		t.Errorf("rest = %q, want %q", got, "file-a\r\n")
	}
}

func TestFindExecStart_NotYetPresent(t *testing.T) {
	// Only the echoed command (with literal $$) has arrived — no real marker.
	buf := []byte("printf '__RUNTM_%d_S\\n' \"$$\"; ls\r\n")
	if _, _, ok := findExecStart(buf); ok {
		t.Fatal("must not match the echoed command line containing $$")
	}
}

func TestFindExecEnd(t *testing.T) {
	buf := []byte("hello world\r\n__RUNTM_4242_E0\r\n")
	out, code, ok := findExecEnd(buf, "4242")
	if !ok {
		t.Fatal("expected end marker to be found")
	}
	if code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	if got := string(out); got != "hello world\r\n" {
		t.Errorf("output = %q, want %q", got, "hello world\r\n")
	}
}

func TestFindExecEnd_NonZeroCode(t *testing.T) {
	buf := []byte("boom\r\n__RUNTM_77_E13\r\n")
	out, code, ok := findExecEnd(buf, "77")
	if !ok {
		t.Fatal("expected end marker")
	}
	if code != 13 {
		t.Errorf("code = %d, want 13", code)
	}
	if string(out) != "boom\r\n" {
		t.Errorf("output = %q, want boom", string(out))
	}
}

func TestFindExecEnd_WrongPidIgnored(t *testing.T) {
	// An end marker for a different pid (shouldn't happen, but be strict).
	buf := []byte("out\r\n__RUNTM_999_E0\r\n")
	if _, _, ok := findExecEnd(buf, "4242"); ok {
		t.Fatal("must not match end marker for a different pid")
	}
}

func TestStripLeadingNewline(t *testing.T) {
	cases := map[string]string{
		"\nhello":   "hello",
		"\r\nhello": "hello",
		"hello":     "hello",
		"":          "",
	}
	for in, want := range cases {
		if got := string(stripLeadingNewline([]byte(in))); got != want {
			t.Errorf("stripLeadingNewline(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- --json stream splitting ---------------------------------------------

func TestSplitExecStreams(t *testing.T) {
	out, errOut := splitExecStreams([]byte("on stdout\r\n__RUNTM_4242_M\r\non stderr\r\n"), "4242")
	if got := string(out); got != "on stdout\r\n" {
		t.Errorf("stdout = %q, want %q", got, "on stdout\r\n")
	}
	if got := string(errOut); got != "on stderr\r\n" {
		t.Errorf("stderr = %q, want %q", got, "on stderr\r\n")
	}
}

func TestSplitExecStreams_EmptyStderr(t *testing.T) {
	out, errOut := splitExecStreams([]byte("only stdout\r\n__RUNTM_7_M\r\n"), "7")
	if string(out) != "only stdout\r\n" {
		t.Errorf("stdout = %q", string(out))
	}
	if len(errOut) != 0 {
		t.Errorf("stderr = %q, want empty", string(errOut))
	}
}

func TestSplitExecStreams_NoMarkerIsAllStdout(t *testing.T) {
	// A shell that died before printing the mid marker: don't lose the output.
	out, errOut := splitExecStreams([]byte("partial output\r\n"), "4242")
	if string(out) != "partial output\r\n" {
		t.Errorf("stdout = %q", string(out))
	}
	if errOut != nil {
		t.Errorf("stderr = %q, want nil", string(errOut))
	}
}

func TestSplitExecStreams_WrongPidIgnored(t *testing.T) {
	out, errOut := splitExecStreams([]byte("a\r\n__RUNTM_999_M\r\nb\r\n"), "4242")
	if string(out) != "a\r\n__RUNTM_999_M\r\nb\r\n" {
		t.Errorf("stdout = %q, want the whole buffer", string(out))
	}
	if errOut != nil {
		t.Errorf("stderr = %q, want nil", string(errOut))
	}
}

func TestNormalizeExecOutput(t *testing.T) {
	// PTY line endings must not leak into JSON string values.
	cases := map[string]string{
		"\r\nline one\r\nline two\r\n": "line one\nline two\n",
		"no trailing":                  "no trailing",
		"":                             "",
	}
	for in, want := range cases {
		if got := normalizeExecOutput([]byte(in)); got != want {
			t.Errorf("normalizeExecOutput(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- payload construction -------------------------------------------------

// payloadCommand recovers the command execPayload encoded, so the tests can
// assert on what will actually run rather than on the wrapper's scaffolding.
func payloadCommand(t *testing.T, payload string) string {
	t.Helper()
	const open = "printf %s '"
	i := strings.Index(payload, open)
	if i < 0 {
		t.Fatalf("payload does not carry an encoded command: %q", payload)
	}
	rest := payload[i+len(open):]
	j := strings.Index(rest, "'")
	if j < 0 {
		t.Fatalf("unterminated encoded command: %q", payload)
	}
	decoded, err := base64.StdEncoding.DecodeString(rest[:j])
	if err != nil {
		t.Fatalf("command is not valid base64: %v", err)
	}
	return string(decoded)
}

func TestExecPayloadDisablesHistoryExpansion(t *testing.T) {
	// Bash history expansion rewrites '!' before the command runs, which has
	// silently corrupted heredocs and commit messages. The subshell probe
	// matters: `set +H` aborts dash outright, so `set +H || true` would take
	// the shell down before the fallback could run.
	for _, split := range []bool{false, true} {
		payload := execPayload("echo hi", split)
		if !strings.HasPrefix(payload, "if (set +H) 2>/dev/null; then set +H; fi\n") {
			t.Errorf("split=%v: payload must start by disabling history expansion, got %q", split, payload)
		}
	}
}

func TestExecPayloadEncodesCommand(t *testing.T) {
	// The real guard against history expansion: a '!' the caller wrote must
	// never reach a line the interactive shell reads, because expansion
	// happens as that line is accepted. Encoded, `!!` stays literal.
	const cmdLine = `git commit -m "fix: don't drop events!!"`
	for _, split := range []bool{false, true} {
		payload := execPayload(cmdLine, split)
		if strings.Contains(payload, "!") {
			t.Errorf("split=%v: payload must not carry a raw '!', got %q", split, payload)
		}
		if got := payloadCommand(t, payload); got != cmdLine {
			t.Errorf("split=%v: encoded command = %q, want %q", split, got, cmdLine)
		}
	}
}

func TestExecPayloadEncodesMultilineCommand(t *testing.T) {
	// Inlined, a heredoc's newlines split the wrapper across lines, so the end
	// marker never printed and the call hung until it timed out.
	cmdLine := "cat <<EOF\nhello\nEOF"
	for _, split := range []bool{false, true} {
		payload := execPayload(cmdLine, split)
		if got := payloadCommand(t, payload); got != cmdLine {
			t.Errorf("split=%v: encoded command = %q, want %q", split, got, cmdLine)
		}
		// The wrapper itself stays on one line after the guard.
		if body := payload[strings.Index(payload, "\n")+1:]; strings.Count(body, "\n") != 1 {
			t.Errorf("split=%v: wrapper must be a single line, got %q", split, body)
		}
	}
}

func TestExecPayloadFailsLoudlyWithoutBase64(t *testing.T) {
	// A missing base64 decodes to nothing, and running nothing would report
	// success for a command that never executed.
	for _, split := range []bool{false, true} {
		payload := execPayload("npm test", split)
		if !strings.Contains(payload, "exit 127") {
			t.Errorf("split=%v: payload must fail when base64 is unavailable, got %q", split, payload)
		}
	}
}

func TestExecPayloadRunsCommandInSubshell(t *testing.T) {
	// A bare `exit 3` in the command used to kill the wrapper shell before it
	// printed the end marker, losing both the output and the exit code.
	for _, split := range []bool{false, true} {
		payload := execPayload("exit 3", split)
		if !strings.Contains(payload, `( eval "$__c" )`) {
			t.Errorf("split=%v: command must run in a subshell, got %q", split, payload)
		}
	}
}

func TestExecPayloadMergedStreamsByDefault(t *testing.T) {
	payload := execPayload("npm test", false)
	if strings.Contains(payload, "_M\\n") {
		t.Error("default payload must not emit the stdout/stderr mid marker")
	}
	if strings.Contains(payload, "mktemp") {
		t.Error("default payload must not redirect stderr to a file")
	}
	if got := payloadCommand(t, payload); got != "npm test" {
		t.Errorf("encoded command = %q, want %q", got, "npm test")
	}
}

func TestExecPayloadSplitStreams(t *testing.T) {
	payload := execPayload("npm test", true)
	for _, want := range []string{
		`( eval "$__c" ) 2>"$__errf"`, // stderr captured, not interleaved
		`_M\n`,                        // mid marker separates the streams
		`cat "$__errf"`,               // stderr replayed after the marker
		`rm -f "$__errf"`,             // and cleaned up
	} {
		if !strings.Contains(payload, want) {
			t.Errorf("split payload missing %q\ngot: %s", want, payload)
		}
	}
	// The exit code must be the command's, captured before the stderr replay.
	if !strings.Contains(payload, `2>"$__errf"; __rc=$?;`) {
		t.Errorf("exit code must be captured immediately after the command, got: %s", payload)
	}
}

func TestSessionExecHasJSONFlag(t *testing.T) {
	cmd := newSessionExec(NewRuntime(&GlobalFlags{}))
	if cmd.Flags().Lookup("json") == nil {
		t.Fatal("session exec must expose --json")
	}
}
