package clientjourneys

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// Client is one isolated invocation context for the unchanged wip binary
// (step-07). Each Client gets its own HOME, XDG_CONFIG_HOME and
// XDG_DATA_HOME under the harness temp dir, so:
//
//   - the OS-private credential registry
//     (<config>/wip/sync/credentials.json) and
//   - the cloned local store (<data>/wip/<host>/wip.db)
//
// are per-identity and per-case — never shared, never hand-edited, and
// never the operator's real ~/.config or ~/.local/share. All env vars
// that could leak the client's state or identity outside the sandbox
// (WIP_*, XDG_*, GIT_*, HOME) are scrubbed before ours are applied.
//
// Every invocation is recorded as one evidence step ("EXEC") whose
// request headers carry the sandbox paths, whose request body carries
// any stdin/PTY answers, and whose response body is the combined
// stdout/stderr transcript. Wire-level HTTP evidence comes from the
// faultProxy, which records every proxied exchange into the same case
// file; res.Wire attributes the proxy calls made during that invocation.
type Client struct {
	h    *Harness
	name string

	root       string // <harness>/clients/<name>
	home       string
	configHome string
	dataHome   string
	work       string // scratch cwd for non-repo commands

	env []string
}

// execTimeout bounds one client invocation. The client's own HTTP
// timeout is 30s; PTY `wip init` journeys may run a first sync inline.
const execTimeout = 180 * time.Second

func newClient(h *Harness, name string) *Client {
	root := filepath.Join(h.tempDir, "clients", name)
	home := filepath.Join(root, "home")
	configHome := filepath.Join(root, "xdg-config")
	dataHome := filepath.Join(root, "xdg-data")
	work := filepath.Join(root, "work")
	for _, d := range []string{home, configHome, dataHome, work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			h.t.Fatalf("clientjourneys: create client dirs: %v", err)
		}
	}
	return &Client{
		h:          h,
		name:       name,
		root:       root,
		home:       home,
		configHome: configHome,
		dataHome:   dataHome,
		work:       work,
		env:        clientEnv(home, configHome, dataHome),
	}
}

// proxyEnvKeys are dropped regardless of case: Go's http transport
// honors them and an operator proxy must never see (or reshape) client
// traffic that is contractually loopback-only.
var proxyEnvKeys = map[string]bool{
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "all_proxy": true, "no_proxy": true,
}

// clientEnv builds the subprocess environment: the operator's env minus
// every variable that could redirect client state, identity, or network
// path outside the sandbox, plus our isolated roots.
func clientEnv(home, configHome, dataHome string) []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch {
		case key == "HOME" || key == "XDG_CONFIG_HOME" || key == "XDG_DATA_HOME" ||
			key == "GIT_CONFIG_NOSYSTEM":
			continue
		case proxyEnvKeys[key]:
			continue
		case strings.HasPrefix(key, "WIP_") || strings.HasPrefix(key, "XDG_") || strings.HasPrefix(key, "GIT_"):
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+configHome,
		"XDG_DATA_HOME="+dataHome,
		"GIT_CONFIG_NOSYSTEM=1",
	)
}

// Root returns the client's sandbox root (for assertions/snapshots).
func (c *Client) Root() string { return c.root }

// ConfigHome is $XDG_CONFIG_HOME — the client's config + credential
// registry live under <ConfigHome>/wip.
func (c *Client) ConfigHome() string { return c.configHome }

// DataHome is $XDG_DATA_HOME — the cloned store lives under
// <DataHome>/wip/<host>/wip.db.
func (c *Client) DataHome() string { return c.dataHome }

// CredentialPath is the OS-private credential registry the client
// maintains itself (read-only for us — acceptance forbids hand edits).
func (c *Client) CredentialPath() string {
	return filepath.Join(c.configHome, "wip", "sync", "credentials.json")
}

// SyncDir is the directory holding credentials.json and pending
// creation records (create-*.json).
func (c *Client) SyncDir() string {
	return filepath.Join(c.configHome, "wip", "sync")
}

// ---------------------------------------------------------------------
// Client-written state inspection (read-only — the acceptance forbids
// hand-editing the registry; we only ever READ what the client wrote)
// ---------------------------------------------------------------------

// savedConnection mirrors the client's private credentials struct
// (internal/verbs/sync/auth.go — exported JSON field names, no tags).
type savedConnection struct {
	Server    string `json:"Server"`
	Account   string `json:"Account"`
	Token     string `json:"Token"`
	Provider  string `json:"Provider"`
	Audience  string `json:"Audience"`
	Session   string `json:"Session"`
	LoggedOut bool   `json:"LoggedOut"`
}

// credentialRegistryFile mirrors connectionRegistry (version 1) plus
// the legacy single-credential shape loadRegistry still accepts.
type credentialRegistryFile struct {
	Version     int                        `json:"Version"`
	Connections map[string]savedConnection `json:"Connections"`
	// Legacy shape: a bare credentials object (Server set, no Version).
	Server  string `json:"Server"`
	Account string `json:"Account"`
	Token   string `json:"Token"`
}

// ReadCredentials parses the client-written credential registry. It
// NEVER writes to it — inspection only. Returns nil when the file does
// not exist yet.
func (c *Client) ReadCredentials(t testingT) map[string]savedConnection {
	t.Helper()
	raw, err := os.ReadFile(c.CredentialPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("clientjourneys: read credential registry: %v", err)
	}
	var reg credentialRegistryFile
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatalf("clientjourneys: parse credential registry: %v", err)
	}
	out := map[string]savedConnection{}
	if len(reg.Connections) > 0 {
		for name, conn := range reg.Connections {
			out[name] = conn
		}
		return out
	}
	if reg.Server != "" {
		out["default"] = savedConnection{Server: reg.Server, Account: reg.Account, Token: reg.Token}
	}
	return out
}

// PendingCreationFiles lists retained create-*.json records in the
// client's sync dir (the lost-response recovery state, client §7).
func (c *Client) PendingCreationFiles(t testingT) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(c.SyncDir(), "create-*.json"))
	if err != nil {
		t.Fatalf("clientjourneys: glob pending creations: %v", err)
	}
	return matches
}

// ReadPendingCreation parses one retained creation record.
func (c *Client) ReadPendingCreation(t testingT, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("clientjourneys: read pending creation %s: %v", path, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("clientjourneys: parse pending creation %s: %v", path, err)
	}
	return out
}

// StoreDB locates the client's cloned store database under its isolated
// XDG_DATA_HOME ($XDG_DATA_HOME/wip/<host>/wip.db). Returns "" when the
// client has not opened a store yet.
func (c *Client) StoreDB(t testingT) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(c.dataHome, "wip", "*", "wip.db"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// FileMode returns the permission bits of path (for the 0600/0700
// privacy assertions on client-written credential state).
func fileMode(t testingT, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("clientjourneys: stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

// testingT is the *testing.T surface these helpers need (kept narrow so
// helpers stay usable from any test file in the package).
type testingT interface {
	Helper()
	Fatalf(format string, args ...any)
}

// Mkdir creates a scratch directory under the client's work root.
func (c *Client) Mkdir(name string) string {
	dir := filepath.Join(c.work, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.h.t.Fatalf("clientjourneys: mkdir %s: %v", dir, err)
	}
	return dir
}

// GitClone prepares an ordinary git checkout skeleton: `git init` plus
// `origin` pointing at remoteURL — exactly what `wip init` consumes
// (journey inventory J3/J9). No commits are needed; the store records
// the remote identity, not history. Git runs with the client's isolated
// env so no operator git config leaks in.
func (c *Client) GitClone(dir, remoteURL string) {
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", remoteURL},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = c.env
		if out, err := cmd.CombinedOutput(); err != nil {
			c.h.t.Fatalf("clientjourneys: git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
}

// WriteConfig writes <configHome>/wip/config.yaml (the client's user
// config override merged over the shipped default) and records it as a
// SNAPSHOT evidence step so reviewers see exactly what the client read.
func (c *Client) WriteConfig(body string) {
	dir := filepath.Join(c.configHome, "wip")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		c.h.t.Fatalf("clientjourneys: mkdir config dir: %v", err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		c.h.t.Fatalf("clientjourneys: write config.yaml: %v", err)
	}
	c.h.cr.RecordExchange(runner.Exchange{
		Method:        "SNAPSHOT",
		Path:          path,
		Response:      &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/yaml"}}},
		ResponseBody:  []byte(body),
		ResponseCT:    "application/yaml",
		RequestHeader: http.Header{"X-Client": {c.name}},
	})
}

// PasswordFile writes the account password to a protected regular file
// (0600) for --password-file, and returns its path. The password itself
// is already registered with runner.Secrets by prepareAccounts; the
// file is never serialized into evidence (stdin/args only).
func (c *Client) PasswordFile(password string) string {
	dir := filepath.Join(c.root, "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		c.h.t.Fatalf("clientjourneys: mkdir secrets dir: %v", err)
	}
	path := filepath.Join(dir, "password")
	if err := os.WriteFile(path, []byte(password), 0o600); err != nil {
		c.h.t.Fatalf("clientjourneys: write password file: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		c.h.t.Fatalf("clientjourneys: chmod password file: %v", err)
	}
	return path
}

// ExecResult is one recorded client invocation.
type ExecResult struct {
	Step       int        // evidence step seq in the parallel case file
	ExitCode   int        // process exit code (128+n on signal)
	Stdout     string     // child stdout (pty runs merge stderr in)
	Stderr     string     // child stderr (empty for pty runs)
	Transcript []byte     // exact bytes recorded as the step response body
	Wire       []wireCall // proxy calls made during this invocation
	Err        error      // harness-level failure (spawn/timeout), never a client verdict
}

// Run executes `wip <args...>` with cwd = the client's work dir, no
// stdin, and the isolated env. Non-interactive journeys only — anything
// that may prompt must use RunInteractive.
func (c *Client) Run(args ...string) *ExecResult {
	return c.exec(context.Background(), c.work, nil, false, args...)
}

// RunIn executes `wip <args...>` with an explicit working directory
// (usually a GitClone checkout).
func (c *Client) RunIn(dir string, args ...string) *ExecResult {
	return c.exec(context.Background(), dir, nil, false, args...)
}

// RunInteractive executes `wip <args...>` under a real PTY (via
// util-linux `script`) so IsTerminal(stdin) is true and the client's
// prompt paths activate — required for `wip init` onboarding journeys,
// which refuse prompts under --json (client §6.4, journey inventory J9).
// answers are fed as newline-terminated lines on stdin in order; the
// PTY echoes them into the transcript. Provide exactly the answers the
// prompt sequence needs — an early EOF makes ui.choose pick option 0.
func (c *Client) RunInteractive(dir string, answers []string, args ...string) *ExecResult {
	input := strings.Join(answers, "\n")
	if len(answers) > 0 {
		input += "\n"
	}
	return c.exec(context.Background(), dir, []byte(input), true, args...)
}

// RunExternal executes an arbitrary argv under the client's isolated env —
// e.g. `timeout -s TERM -k 5s 20s <wip> plumbing sync watch ...` to bound a
// long-running verb the client's own flags cannot self-limit (watch loops
// until a signal). dir is the working directory; argv[0] resolves on the
// client's PATH. The invocation is still recorded as one EXEC evidence
// step; the Path field shows the full argv.
//
// Like every exec path it is synchronous — callers needing mid-flight
// coordination (upload while watching) run it on a goroutine and collect
// the *ExecResult from a channel. execArgv performs no t.Fatalf on the
// non-PTY path, so that use is safe.
func (c *Client) RunExternal(dir string, argv ...string) *ExecResult {
	return c.execArgv(context.Background(), dir, nil, false, strings.Join(argv, " "), argv...)
}

// exec is the single funnel: spawn, capture, record evidence, attribute
// wire calls.
func (c *Client) exec(ctx context.Context, dir string, stdin []byte, pty bool, args ...string) *ExecResult {
	c.h.t.Helper()
	bin := ensureClientBinary(c.h.t)
	argv := append([]string{bin}, args...)
	return c.execArgv(ctx, dir, stdin, pty, "wip "+strings.Join(args, " "), argv...)
}

// execArgv is exec's argv-general form: the first element is the program,
// the rest its arguments, and display is the evidence Path label.
func (c *Client) execArgv(ctx context.Context, dir string, stdin []byte, pty bool, display string, argv ...string) *ExecResult {
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()

	wireMark := c.h.proxy.Len()

	var cmd *exec.Cmd
	var stdinReader *bytes.Reader
	if pty {
		scriptPath, err := exec.LookPath("script")
		if err != nil {
			c.h.t.Fatalf("clientjourneys: interactive runs need util-linux `script` on PATH: %v", err)
		}
		// `script -qec '<cmd>' /dev/null`: child gets a real pty for
		// stdin/stdout/stderr; -e propagates the child exit code; the
		// typescript goes to /dev/null (the captured stream IS the
		// transcript). stdin is our pipe of answers.
		var quoted []string
		for _, a := range argv {
			quoted = append(quoted, shellQuote(a))
		}
		cmd = exec.CommandContext(ctx, scriptPath, "-qec", strings.Join(quoted, " "), "/dev/null")
		stdinReader = bytes.NewReader(stdin)
	} else {
		cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
		if stdin != nil {
			stdinReader = bytes.NewReader(stdin)
		}
	}
	cmd.Dir = dir
	cmd.Env = c.env

	var stdout, stderr bytes.Buffer
	if pty {
		// The pty merges streams; script's own stdout is the transcript.
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	} else {
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	}
	if stdinReader != nil {
		cmd.Stdin = stdinReader
	}

	err := cmd.Run()
	res := &ExecResult{Wire: c.h.proxy.Since(wireMark)}
	res.Stdout = stdout.String()
	res.Stderr = stderr.String()

	transcript := stdout.Bytes()
	// For PTY runs the child's stderr is already merged into the pty
	// stream; stderr here carries `script`'s own diagnostics only —
	// appended under the same marker convention when present.
	if len(stderr.Bytes()) > 0 {
		transcript = append(transcript, []byte("\n--- stderr ---\n")...)
		transcript = append(transcript, stderr.Bytes()...)
	}
	res.Transcript = transcript

	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			res.Err = fmt.Errorf("spawn %v: %w", argv, err)
			// Still record the (empty) step so evidence shows the attempt.
		}
	}
	res.ExitCode = exitCode

	// Evidence step: one EXEC record per invocation. Headers carry the
	// sandbox identity (isolation proof); body = stdin answers (PTY) or
	// empty; response body = transcript. Exit code rides in StatusCode.
	hdr := http.Header{}
	hdr.Set("X-Client-Name", c.name)
	hdr.Set("X-Client-Root", c.root)
	hdr.Set("X-Client-Home", c.home)
	hdr.Set("X-Client-Config-Home", c.configHome)
	hdr.Set("X-Client-Data-Home", c.dataHome)
	hdr.Set("X-Client-Workdir", dir)
	if pty {
		hdr.Set("X-Client-Tty", "pty")
	}
	res.Step = c.h.cr.RecordExchange(runner.Exchange{
		Method:        "EXEC",
		Path:          display,
		RequestHeader: hdr,
		RequestBody:   stdin,
		RequestCT:     "text/plain",
		Response: &http.Response{
			StatusCode: exitCode,
			Status:     fmt.Sprintf("%d exec", exitCode),
			Header:     http.Header{"Content-Type": {"text/plain"}},
		},
		ResponseBody: transcript,
		ResponseCT:   "text/plain",
	})
	return res
}

// shellQuote single-quotes one argv element for `sh -c` under `script`.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
