// Package cloud implements the Cloud (wip-cloud / Laravel) target adapter
// (§3.1). It replicates the proven disposable-fixture recipe from
// wip/internal/store/shared_exchange_test.go startLaravelFixture, owned by
// this repo: createdb → env block → artisan migrate → php -S → GET /up
// readiness, with provisioning delegated to our own provision.php.
package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// adapterVersion is recorded in evidence (§4.5).
const adapterVersion = "cloud-adapter/0.1.0"

// fixedTestAppKey is the disposable-key convention from prior art
// (shared_exchange_test.go:75); it protects nothing real.
const fixedTestAppKey = "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func init() {
	runner.RegisterAdapter(New())
}

// Adapter is the Cloud target adapter.
type Adapter struct{}

// New returns the Cloud adapter.
func New() *Adapter { return &Adapter{} }

// Name implements runner.Adapter.
func (a *Adapter) Name() string { return "cloud" }

// Version implements runner.Adapter.
func (a *Adapter) Version() string { return adapterVersion }

// Capabilities implements runner.CapabilityReporter (§2.3).
func (a *Adapter) Capabilities() []string {
	return []string{"provision", "mutate", "feed_rows", "blob_seeds"}
}

// cloudConfig is the typed form of the descriptor's adapter_config (§1.2).
type cloudConfig struct {
	CloudPath      string `json:"cloud_path"`
	ExpectRevision string `json:"expect_revision"`
	PGHost         string `json:"pg_host"`
	PGPort         string `json:"pg_port"`
	EnvWrapper     string `json:"env_wrapper"`
	OverlapProbe   bool   `json:"overlap_probe"`
}

// state holds the adapter-private handles a Target.Private points at (§2.1).
type state struct {
	cfg       cloudConfig
	cloudPath string
	dbName    string
	env       []string
	server    *exec.Cmd
	serverLog *os.File
	tempDir   string
	cacheDir  string
	probe     string
	gateway   *httptest.Server
}

// decodeConfig strictly decodes adapter_config into cloudConfig so typos
// cannot silently disable safety rails (§1.2).
func decodeConfig(m map[string]any) (cloudConfig, error) {
	var cfg cloudConfig
	if m == nil {
		return cfg, errors.New("adapter_config is required for the cloud adapter")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return cfg, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("adapter_config: %w", err)
	}
	if cfg.CloudPath == "" {
		return cfg, errors.New("adapter_config.cloud_path is required")
	}
	if cfg.PGHost == "" {
		cfg.PGHost = "/var/run/postgresql"
	}
	if cfg.PGPort == "" {
		cfg.PGPort = "5432"
	}
	return cfg, nil
}

// command builds an exec.Cmd for a provisioning/lifecycle tool. When
// env_wrapper is configured and the tool is not already on PATH, the
// command runs through the wrapper (§3.1: "on PATH directly or via
// cfg.env_wrapper" — a go test already inside the wrapper finds the tools
// directly and avoids nested proot).
func (s *state) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	if s.cfg.EnvWrapper != "" {
		if _, err := exec.LookPath(name); err != nil {
			full := append([]string{name}, args...)
			return exec.CommandContext(ctx, s.cfg.EnvWrapper, full...)
		}
	}
	return exec.CommandContext(ctx, name, args...)
}

// run executes a short-lived tool command, returning combined output.
func (s *state) run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := s.command(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = s.env
	return cmd.CombinedOutput()
}

// provisionPHPPath locates our provision.php next to this source file.
func provisionPHPPath() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("cannot locate provision.php")
	}
	return filepath.Join(filepath.Dir(file), "provision.php"), nil
}

// setupPHPIni builds a run-local PHP ini scan dir: it copies every .ini
// from PHP's discovered scan dir (preserving extension loading) and adds
// 99-wip-conformance.ini raising upload limits past the 32 MiB blob
// ceiling. Returns "" when the scan dir cannot be discovered — the caller
// then leaves PHP_INI_SCAN_DIR unset and PHP uses its defaults.
func (s *state) setupPHPIni(ctx context.Context) (string, error) {
	out, err := s.run(ctx, "", "php", "--ini")
	if err != nil {
		return "", fmt.Errorf("php --ini: %w", err)
	}
	scanDir := ""
	for _, line := range strings.Split(string(out), "\n") {
		if i := strings.Index(line, "Scan for additional .ini files in:"); i >= 0 {
			rest := strings.TrimSpace(line[i+len("Scan for additional .ini files in:"):])
			scanDir = strings.Trim(strings.TrimSpace(strings.TrimPrefix(rest, ":")), `"`)
		}
	}
	if scanDir == "" {
		return "", nil
	}
	entries, err := os.ReadDir(scanDir)
	if err != nil {
		return "", err
	}
	iniDir := filepath.Join(s.tempDir, "php-ini")
	if err := os.MkdirAll(iniDir, 0o755); err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ini") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(scanDir, e.Name()))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(iniDir, e.Name()), data, 0o644); err != nil {
			return "", err
		}
	}
	override := "post_max_size=64M\n" +
		"upload_max_filesize=64M\n" +
		"memory_limit=512M\n" +
		"max_execution_time=300\n" +
		"max_input_time=300\n"
	if err := os.WriteFile(filepath.Join(iniDir, "99-wip-conformance.ini"), []byte(override), 0o644); err != nil {
		return "", err
	}
	return iniDir, nil
}

// ---------------------------------------------------------------------------
// Start (§3.1)
// ---------------------------------------------------------------------------

// Start brings up the disposable Cloud target.
func (a *Adapter) Start(ctx context.Context, cfg runner.TargetConfig) (target *runner.Target, retErr error) {
	cc, err := decodeConfig(cfg.AdapterConfig)
	if err != nil {
		return nil, err
	}
	cloudPath, err := filepath.Abs(cc.CloudPath)
	if err != nil {
		return nil, err
	}

	t := &runner.Target{
		Name:           cfg.Name,
		Adapter:        a.Name(),
		AdapterVersion: a.Version(),
		RunID:          cfg.RunID,
		AllowRemote:    cfg.AllowRemote,
		Revision: runner.Revision{
			Runtime: map[string]string{},
			Extras:  map[string]string{},
		},
	}

	s := &state{cfg: cc, cloudPath: cloudPath}
	// Any failure past this point must not leak the disposable DB,
	// tempdir or server process — the same §3.1 cleanup Stop performs.
	defer func() {
		if retErr != nil {
			_ = s.cleanup()
		}
	}()

	// 1. Preconditions (fail fast): git checkout, vendor/, revision pin.
	if _, err := os.Stat(filepath.Join(cloudPath, "vendor", "autoload.php")); err != nil {
		return t, fmt.Errorf("cloud_path %s lacks vendor/autoload.php — run composer install first (documented prerequisite, §8 OQ-2): %w", cloudPath, err)
	}
	head, err := gitOutput(cloudPath, "rev-parse", "HEAD")
	if err != nil {
		return t, fmt.Errorf("cloud_path %s is not a git checkout: %w", cloudPath, err)
	}
	t.Revision.VCSRevision = strings.TrimSpace(head)
	status, err := gitOutput(cloudPath, "status", "--porcelain")
	if err != nil {
		return t, fmt.Errorf("git status failed: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(status), "\n") {
		if line != "" {
			t.Revision.VCSDirty = append(t.Revision.VCSDirty, line)
		}
	}
	t.Revision.RevisionMatch = cc.ExpectRevision == "" || t.Revision.VCSRevision == cc.ExpectRevision
	if !t.Revision.RevisionMatch {
		return t, fmt.Errorf("revision pin mismatch: HEAD %s != expect_revision %s", t.Revision.VCSRevision, cc.ExpectRevision)
	}

	// 2. Disposable database.
	dbName := "wip_conformance_" + cfg.RunID
	if out, err := s.run(ctx, "", "createdb", "-h", cc.PGHost, "-p", cc.PGPort, "--encoding=UTF8", "--template=template0", dbName); err != nil {
		return t, fmt.Errorf("createdb %s: %v: %s", dbName, err, out)
	}
	s.dbName = dbName // cleanup owns only a database successfully created here

	// 3. Environment block (§3.1 verbatim + DB_URL= clear).
	tempDir, err := os.MkdirTemp("", "wip-conformance-cloud-")
	if err != nil {
		return t, err
	}
	s.tempDir = tempDir
	cacheDir := filepath.Join(tempDir, "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return t, err
	}
	s.cacheDir = cacheDir
	storageDir := filepath.Join(tempDir, "storage")
	for _, dir := range []string{"app/private", "framework/views", "framework/cache", "logs"} {
		if err := os.MkdirAll(filepath.Join(storageDir, dir), 0o700); err != nil {
			return t, err
		}
	}

	pgUser := os.Getenv("USER")
	if pgUser == "" {
		if u, err := user.Current(); err == nil {
			pgUser = u.Username
		}
	}
	s.env = append(os.Environ(),
		"APP_ENV=testing",
		"APP_DEBUG=false",
		"LARAVEL_STORAGE_PATH="+storageDir,
		"SYNC_BLOB_DISK=local",
		"APP_KEY="+fixedTestAppKey,
		"APP_CONFIG_CACHE="+filepath.Join(cacheDir, "config.php"),
		"APP_ROUTES_CACHE="+filepath.Join(cacheDir, "routes.php"),
		"DB_URL=",
		"DB_CONNECTION=pgsql",
		"DB_HOST="+cc.PGHost,
		"DB_PORT="+cc.PGPort,
		"DB_DATABASE="+dbName,
		"DB_USERNAME="+pgUser,
		"DB_PASSWORD=",
		"CACHE_STORE=array",
		"SESSION_DRIVER=database",
		"SESSION_SECURE_COOKIE=false",
		"QUEUE_CONNECTION=sync",
		"MAIL_MAILER=array",
		"WIP_CONFORMANCE_CLOUD_PATH="+cloudPath,
	)

	// 3b. PHP ini overlay. PHP_INI_SCAN_DIR REPLACES the default scan dir,
	// so populate a run dir with the discovered extension ini set plus our
	// own limits — post_max_size must exceed the 32 MiB blob ceiling or
	// Symfony throws PostTooLargeException (413) before the app's own check.
	if iniDir, err := s.setupPHPIni(ctx); err == nil && iniDir != "" {
		s.env = append(s.env, "PHP_INI_SCAN_DIR="+iniDir)
		t.Revision.Extras["php_ini_scan_dir"] = iniDir
	}

	// 4. Migrate.
	if out, err := s.run(ctx, cloudPath, "php", "artisan", "migrate", "--force", "--no-interaction"); err != nil {
		return t, fmt.Errorf("php artisan migrate: %v: %s", err, tail(out, 2000))
	}

	// 5. Runtime versions (§1.4).
	if out, err := s.run(ctx, cloudPath, "php", "-v"); err == nil {
		t.Revision.Runtime["php"] = firstLine(string(out))
	}
	if out, err := s.run(ctx, "", "psql", "-h", cc.PGHost, "-p", cc.PGPort, "-d", dbName, "-tAc", "show server_version"); err == nil {
		t.Revision.Runtime["postgres"] = strings.TrimSpace(string(out))
	}
	if sum, err := fileSHA256(filepath.Join(cloudPath, "composer.lock")); err == nil {
		t.Revision.Runtime["composer_lock_sha256"] = sum
	}
	t.Revision.Extras["cloud_path"] = cloudPath
	t.Revision.Extras["db_name"] = dbName
	// OQ-1 caveat (§8): workers parallelize requests but each gets its own
	// array cache — throttle counters are per-worker, documented here.
	t.Revision.Extras["php_cli_server_workers"] = "4"

	// 6. Serve: free port → php -S in its own process group (§3.1).
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return t, err
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	logPath := filepath.Join(tempDir, "php-server.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return t, err
	}
	s.serverLog = logFile

	// Mirror adapter.log into the evidence dir when the runner supplied one.
	var logWriters []io.Writer
	logWriters = append(logWriters, logFile)
	if cfg.RunDir != "" {
		if adapterLog, err := os.OpenFile(filepath.Join(cfg.RunDir, "adapter.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			logWriters = append(logWriters, adapterLog)
		}
	}

	serverEnv := append(append([]string{}, s.env...), "PHP_CLI_SERVER_WORKERS=4")
	router := "public/index.php"
	if cc.OverlapProbe {
		router, err = s.overlapRouter()
		if err != nil {
			return t, err
		}
		serverEnv = append(serverEnv, "WIP_CONFORMANCE_PROBE_DIR="+s.probe)
		t.Revision.Extras["overlap_instrumentation"] = "test-only PHP router: real HTTP kernel/controllers + synchronous QueryExecuted listener + pg_stat_activity blocking chains"
		t.Revision.Extras["overlap_probe_sha256"] = overlapHash()
	}
	cmd := s.command(ctx, "php", "-S", addr, "-t", "public", router)
	cmd.Dir = cloudPath
	cmd.Env = serverEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = io.MultiWriter(logWriters...)
	cmd.Stderr = io.MultiWriter(logWriters...)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return t, fmt.Errorf("php -S start: %w", err)
	}
	s.server = cmd

	// Readiness: GET /up → 200 within 10 s (§3.1). Adapter-internal; never
	// an assertion and never recorded as a case step.
	t.Origin = "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return t, ctx.Err()
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, t.Origin+"/up", nil)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		return t, errors.New("Laravel HTTP server failed readiness (GET /up != 200 within 10s)")
	}
	if cc.OverlapProbe {
		s.gateway = s.overlapGateway(t.Origin, router)
		t.Origin = s.gateway.URL
		t.Revision.Extras["overlap_worker_routing"] = "each tagged request uses its own PHP HTTP worker; ordinary requests retain normal server"
	}

	t.Private = s
	return t, nil
}

// ---------------------------------------------------------------------------
// Provision (§3.1)
// ---------------------------------------------------------------------------

// Provision runs our scenario-driven provision.php inside the target app's
// own bootstrap (§2.2: Eloquent/actions only, never /api/*).
func (a *Adapter) Provision(ctx context.Context, t *runner.Target, spec runner.ScenarioSpec) (*runner.Manifest, error) {
	s, ok := t.Private.(*state)
	if !ok || s == nil {
		return nil, errors.New("cloud adapter: target has no state")
	}
	payload, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	scenarioFile := filepath.Join(s.tempDir, "scenario-"+sanitize(spec.CaseID)+"-"+randSuffix()+".json")
	if err := os.WriteFile(scenarioFile, payload, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(scenarioFile) // contains passwords — never retained

	phpPath, err := provisionPHPPath()
	if err != nil {
		return nil, err
	}
	cmd := s.command(ctx, "php", phpPath, "provision", scenarioFile)
	cmd.Dir = s.cloudPath
	cmd.Env = s.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("provision.php: %v: %s", err, tail(stderr.Bytes(), 2000))
	}
	var manifest runner.Manifest
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &manifest); err != nil {
		return nil, fmt.Errorf("provision.php manifest: %w (stdout: %s)", err, tail(stdout.Bytes(), 500))
	}
	if manifest.Accounts == nil {
		manifest.Accounts = map[string]runner.AccountEntry{}
	}
	if manifest.Orgs == nil {
		manifest.Orgs = map[string]runner.OrgEntry{}
	}
	if manifest.Repos == nil {
		manifest.Repos = map[string]runner.RepoEntry{}
	}
	return &manifest, nil
}

// Mutate resolves role-refs through the manifest and delegates the concrete
// IDs to provision.php's mutate mode (§2.5, §2.2 admin channel only).
func (a *Adapter) Mutate(ctx context.Context, t *runner.Target, m *runner.Manifest, op runner.Mutation) error {
	s, ok := t.Private.(*state)
	if !ok || s == nil {
		return errors.New("cloud adapter: target has no state")
	}
	payload, err := a.resolveMutation(m, op)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	mutFile := filepath.Join(s.tempDir, "mutate-"+sanitize(string(op.Kind))+"-"+randSuffix()+".json")
	if err := os.WriteFile(mutFile, raw, 0o600); err != nil {
		return err
	}
	defer os.Remove(mutFile)

	phpPath, err := provisionPHPPath()
	if err != nil {
		return err
	}
	cmd := s.command(ctx, "php", phpPath, "mutate", mutFile)
	cmd.Dir = s.cloudPath
	cmd.Env = s.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("provision.php mutate %s: %v: %s", op.Kind, err, tail(out, 2000))
	}
	return nil
}

// resolveMutation maps a role-ref Mutation to concrete IDs via the manifest
// (§2.5). Password passes through for reset_password — it is a secret that
// travels only inside the provisioning channel.
func (a *Adapter) resolveMutation(m *runner.Manifest, op runner.Mutation) (runner.MutationPayload, error) {
	p := runner.MutationPayload{Kind: op.Kind, Password: op.Password}
	switch op.Kind {
	case runner.MutateRevokeMembership, runner.MutateRestoreMembership:
		acct, ok := m.Accounts[op.Account]
		if !ok {
			return p, fmt.Errorf("mutate %s: unknown account ref %q", op.Kind, op.Account)
		}
		org, ok := m.Orgs[op.Org]
		if !ok {
			return p, fmt.Errorf("mutate %s: unknown org ref %q", op.Kind, op.Org)
		}
		p.UserID = acct.UserID
		p.OrgID = org.ID
		p.Role = org.Members[op.Account]
		if p.Role == "" {
			p.Role = "member"
		}
	case runner.MutateRevokeOrigin, runner.MutateRestoreOrigin:
		repo, ok := m.Repos[op.Repo]
		if !ok {
			return p, fmt.Errorf("mutate %s: unknown repo ref %q", op.Kind, op.Repo)
		}
		if repo.ID == "" {
			return p, fmt.Errorf("mutate %s: repo %q has no server ID (ViaAPI not yet captured?)", op.Kind, op.Repo)
		}
		p.RepoID = repo.ID
		p.InstallationID = op.Origin
		if p.InstallationID == "" {
			return p, fmt.Errorf("mutate %s: installation_id (Origin) is required", op.Kind)
		}
	case runner.MutateResetPassword:
		acct, ok := m.Accounts[op.Account]
		if !ok {
			return p, fmt.Errorf("mutate %s: unknown account ref %q", op.Kind, op.Account)
		}
		p.UserID = acct.UserID
		if op.Password == "" {
			return p, fmt.Errorf("mutate %s: new password required", op.Kind)
		}
	default:
		return p, fmt.Errorf("unknown mutation kind %q", op.Kind)
	}
	return p, nil
}

// ---------------------------------------------------------------------------
// Stop (§3.1): process-group kill + dropdb + tempdir cleanup. Idempotent.
// ---------------------------------------------------------------------------

// Stop tears down the disposable target. It kills the php -S PROCESS
// GROUP (PHP_CLI_SERVER_WORKERS=4 can orphan workers that keep the port
// bound), drops only the wip_conformance_* database it created, and
// removes temp dirs.
func (a *Adapter) Stop(ctx context.Context, t *runner.Target) error {
	s, ok := t.Private.(*state)
	if !ok || s == nil {
		return nil
	}
	return s.cleanup()
}

// cleanup releases whatever Start allocated: kills the php -S PROCESS
// GROUP (PHP_CLI_SERVER_WORKERS=4 can orphan workers that keep the port
// bound), drops only the wip_conformance_* database it created, and
// removes temp dirs. Idempotent — safe on partial Starts and repeat
// Stops.
func (s *state) cleanup() error {
	var firstErr error
	if s.gateway != nil {
		s.gateway.Close()
		s.gateway = nil
	}

	// Kill the whole process group (Setpgid at spawn).
	if s.server != nil && s.server.Process != nil {
		pgid, err := syscall.Getpgid(s.server.Process.Pid)
		if err == nil && pgid > 0 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		_ = s.server.Process.Kill()
		_ = s.server.Wait()
		s.server = nil
	}
	if s.serverLog != nil {
		_ = s.serverLog.Close()
		s.serverLog = nil
	}

	// Drop only the disposable database this adapter created.
	if s.dbName != "" && strings.HasPrefix(s.dbName, "wip_conformance_") {
		if out, err := s.run(context.Background(), "", "dropdb", "-h", s.cfg.PGHost, "-p", s.cfg.PGPort, "--force", s.dbName); err != nil {
			firstErr = fmt.Errorf("dropdb %s: %v: %s", s.dbName, err, out)
		}
	}
	if s.tempDir != "" {
		_ = os.RemoveAll(s.tempDir)
		s.tempDir = ""
	}
	return firstErr
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, tail(out, 500))
	}
	return string(out), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func tail(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[len(b)-n:])
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// randSuffix returns a short random suffix for temp file names.
func randSuffix() string {
	return uuid.NewString()[:8]
}
