// Package cases implements the shared conformance case suite (§4, §5.6):
// the suite TestMain (Main), the per-case Session wrapper (§4.2), the
// assertion vocabulary (§6.1), and the versioned data loader (§4.4).
//
// Step-04/05 implement cases.Spec functions against cases.Session; this
// skeleton ships the machinery plus a smoke case proving the pipeline.
package cases

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	// Blank import: registers every adapter implementation (§2.3) before
	// Main resolves the descriptor's adapter: field.
	_ "github.com/procrastivity/wip-server/contract/fixtures/internal/adapters"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// FixtureSetVersion is bumped on assertion-semantics changes (§4.5).
const FixtureSetVersion = "0.1.0-skeleton"

// Suite flags (§1.2, §5.6). Registered at package init so every case
// package's TestMain can call Main.
var (
	flagTarget      = flag.String("target", "", "target descriptor name or path (§1.2); falls back to WIP_CONFORMANCE_TARGET")
	flagFixture     = flag.String("fixture", "", "case-ID glob; non-matching cases skip (§5.6)")
	flagEvidenceDir = flag.String("evidence-dir", "", "override the per-run evidence directory (§5.1)")
)

// suiteState is the per-test-binary run context owned by Main (§5.6).
type suiteState struct {
	cfg         *runner.TargetConfig
	adapter     runner.Adapter
	target      *runner.Target
	recorder    *runner.Recorder
	secrets     *runner.Secrets
	data        *DataLoader
	fixtureGlob string
}

var suite *suiteState

// targetRequested records whether a target was configured for this run.
// Without one (e.g. a bare `go test ./...`), cases skip rather than fail —
// conformance runs always pass --target or WIP_CONFORMANCE_TARGET.
var targetRequested bool

// Main is the suite TestMain (§5.6). Each case package's TestMain calls it:
//
//	func TestMain(m *testing.M) { os.Exit(cases.Main(m)) }
//
// It parses --target/WIP_CONFORMANCE_TARGET, starts the adapter's
// disposable target, runs the package's tests as cases, writes
// run.json + summary.json + divergences.json, runs the §5.4 secret scan,
// and exits non-zero unless the verdict is PASS.
func Main(m *testing.M) (code int) {
	flag.Parse()

	targetRef := *flagTarget
	if targetRef == "" {
		targetRef = os.Getenv("WIP_CONFORMANCE_TARGET")
	}
	if targetRef == "" {
		fmt.Fprintln(os.Stderr, "cases.Main: no --target/WIP_CONFORMANCE_TARGET — cases will skip (§1.2)")
		return m.Run()
	}
	targetRequested = true

	startedAt := time.Now().UTC()
	runID := newRunID()

	cfg, err := runner.LoadTarget(targetRef)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: %v\n", err)
		return 2
	}
	cfg.RunID = runID

	root, err := runner.ModuleRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: %v\n", err)
		return 2
	}
	runDir, err := resolveRunDir(root, cfg.Name, runID, *flagEvidenceDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: %v\n", err)
		return 2
	}
	cfg.RunDir = runDir

	secrets := runner.NewSecrets()
	recorder, err := runner.NewRecorder(runDir, secrets)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: evidence dir: %v\n", err)
		return 2
	}

	adapter, err := runner.AdapterFor(cfg.Adapter)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: %v\n", err)
		return 2
	}

	target, startErr := adapter.Start(context.Background(), *cfg)
	if startErr != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: adapter.Start failed: %v\n", startErr)
		// §6.3: a run that cannot start is still evidence — write the
		// manifest/summary with an environment-level error, then exit.
		verdict := recorder.Finish(runID, target, suiteInfo(root), runEnvironment(cfg), startedAt, startErr)
		fmt.Fprintf(os.Stderr, "cases.Main: run %s verdict %s (evidence: %s)\n", runID, verdict, runDir)
		return 1
	}
	defer func() {
		if err := adapter.Stop(context.Background(), target); err != nil {
			fmt.Fprintf(os.Stderr, "cases.Main: adapter cleanup failed: %v\n", err)
			code = 1
		}
	}()

	data, err := NewDataLoader(filepath.Join(root, "data"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "cases.Main: data loader: %v\n", err)
		verdict := recorder.Finish(runID, target, suiteInfo(root), runEnvironment(cfg), startedAt, err)
		return exitCode(verdict)
	}

	suite = &suiteState{
		cfg:         cfg,
		adapter:     adapter,
		target:      target,
		recorder:    recorder,
		secrets:     secrets,
		data:        data,
		fixtureGlob: *flagFixture,
	}

	code = m.Run()

	verdict := recorder.Finish(runID, target, suiteInfo(root), runEnvironment(cfg), startedAt, nil)
	fmt.Fprintf(os.Stderr, "cases.Main: run %s verdict %s (evidence: %s)\n", runID, verdict, runDir)
	return exitCode(verdict, code)
}

// exitCode maps the §6.3 verdict + go test result to a process exit code:
// non-zero unless PASS (§5.6, §6.3).
func exitCode(verdict string, codes ...int) int {
	for _, c := range codes {
		if c != 0 {
			return 1
		}
	}
	if verdict != runner.RunPass {
		return 1
	}
	return 0
}

func suiteInfo(root string) runner.SuiteInfo {
	info := runner.SuiteInfo{
		Name:              "wip-server-contract/fixtures",
		FixtureSetVersion: FixtureSetVersion,
		GoVersion:         runtime.Version(),
	}
	if out, err := gitOutput(root, "rev-parse", "HEAD"); err == nil {
		info.GitRevision = strings.TrimSpace(out)
	}
	return info
}

func runEnvironment(cfg *runner.TargetConfig) runner.RunEnvironment {
	env := runner.RunEnvironment{
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		EnvWrapper: stringFromConfig(cfg, "env_wrapper"),
		CloudPath:  stringFromConfig(cfg, "cloud_path"),
	}
	return env
}

func stringFromConfig(cfg *runner.TargetConfig, key string) string {
	if cfg == nil || cfg.AdapterConfig == nil {
		return ""
	}
	if v, ok := cfg.AdapterConfig[key].(string); ok {
		return v
	}
	return ""
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// resolveRunDir computes the §5.1 evidence path:
// contract/evidence/runs/<UTC-ts>-<target>-<runid8>/, or the --evidence-dir
// override verbatim.
func resolveRunDir(moduleRoot, targetName, runID, override string) (string, error) {
	if override != "" {
		return filepath.Abs(override)
	}
	ts := time.Now().UTC().Format("20060102T150405Z")
	id8 := runID
	if len(id8) > 8 {
		id8 = id8[len(id8)-8:]
	}
	name := sanitizeName(targetName)
	return filepath.Join(moduleRoot, "..", "evidence", "runs", fmt.Sprintf("%s-%s-%s", ts, name, id8)), nil
}

// newRunID returns a run identifier: UTC timestamp + random suffix. It is
// shared by the evidence dir name and adapter-side disposable resources
// (wip_conformance_<run>, §3.1).
func newRunID() string {
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102t150405z"), uuid.NewString()[:8])
}

func sanitizeName(s string) string {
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

// ---------------------------------------------------------------------------
// Spec / Run (§4.2–§4.3)
// ---------------------------------------------------------------------------

// Spec declares one conformance case (§4.3): stable dotted ID, category,
// mandatory profile citation, the provisioning scenario, and the test body.
type Spec struct {
	ID         string
	Category   string
	ProfileRef string // citation required — assertions trace to profile §x
	// Scenario is runner.ScenarioSpec, *runner.ScenarioSpec, or
	// func(caseID string) runner.ScenarioSpec.
	Scenario any
	// Run executes the case against the Session.
	Run func(t *testing.T, s *Session)
	// Requires lists adapter capabilities the case needs (§2.3); a target
	// lacking one records a skip with reason — never a silent pass.
	Requires []string
	// SkipReason, when non-empty, skips the case unconditionally.
	SkipReason string
}

// ScenarioProvider lets named scenario presets satisfy Spec.Scenario
// (§4.3, §7 handoff table — e.g. cases.SharedOrgPair{}).
type ScenarioProvider interface {
	Scenario(caseID string) runner.ScenarioSpec
}

// normalizeScenario resolves Spec.Scenario into a concrete ScenarioSpec.
func normalizeScenario(v any, caseID string) runner.ScenarioSpec {
	switch s := v.(type) {
	case nil:
		return runner.ScenarioSpec{CaseID: caseID}
	case runner.ScenarioSpec:
		s.CaseID = caseID
		return s
	case *runner.ScenarioSpec:
		out := *s
		out.CaseID = caseID
		return out
	case func(string) runner.ScenarioSpec:
		out := s(caseID)
		out.CaseID = caseID
		return out
	case ScenarioProvider:
		out := s.Scenario(caseID)
		out.CaseID = caseID
		return out
	default:
		return runner.ScenarioSpec{CaseID: caseID}
	}
}

// ---------------------------------------------------------------------------
// Named scenario presets (§4.3, §7). Starting points for step-04/05 —
// extend by review; every preset produces a ScenarioSpec the adapter
// provisions fresh per case.
// ---------------------------------------------------------------------------

// SingleAccount provisions one account (personal org auto-provisions per
// profile §2). Role defaults to "owner".
type SingleAccount struct {
	Role string
}

// Scenario implements ScenarioProvider.
func (p SingleAccount) Scenario(caseID string) runner.ScenarioSpec {
	role := p.Role
	if role == "" {
		role = "owner"
	}
	return runner.ScenarioSpec{
		Accounts: []runner.AccountSpec{{Role: role}},
	}
}

// SharedOrgPair provisions two accounts sharing one org — the baseline
// exchange/lifecycle scenario (profile §11.9 member allowances need a
// role=member doing repo/origin/blob ops).
type SharedOrgPair struct {
	Org    string // org ref, default "team"
	Owner  string // owner account role-ref, default "owner"
	Member string // member account role-ref, default "member"
}

// Scenario implements ScenarioProvider.
func (p SharedOrgPair) Scenario(caseID string) runner.ScenarioSpec {
	org, owner, member := p.Org, p.Owner, p.Member
	if org == "" {
		org = "team"
	}
	if owner == "" {
		owner = "owner"
	}
	if member == "" {
		member = "member"
	}
	return runner.ScenarioSpec{
		Accounts: []runner.AccountSpec{{Role: owner}, {Role: member}},
		Orgs: []runner.OrgSpec{{
			Ref:  org,
			Kind: "shared",
			Members: []runner.OrgMemberSpec{
				{Account: owner, Role: "owner"},
				{Account: member, Role: "member"},
			},
		}},
	}
}

// Run executes one case: provision a fresh scenario, open incremental
// evidence, run the body, and finalize the case record (§4.3, §5.6).
// It is called from a Test function; it is not itself a Test.
func Run(t *testing.T, spec Spec) {
	t.Helper()
	if suite == nil || suite.target == nil {
		if !targetRequested {
			t.Skip("cases.Run: no target configured (--target/WIP_CONFORMANCE_TARGET)")
			return
		}
		t.Fatal("cases.Run: no active suite (cases.Main did not run or Start failed)")
	}
	if spec.ID == "" {
		t.Fatal("cases.Run: Spec.ID is required")
	}
	if spec.ProfileRef == "" {
		t.Fatalf("cases.Run %s: ProfileRef citation is required (§4.3)", spec.ID)
	}

	// --fixture glob filter (§5.6).
	if suite.fixtureGlob != "" && !pathMatch(suite.fixtureGlob, spec.ID) {
		t.Skipf("case %s filtered out by --fixture %q", spec.ID, suite.fixtureGlob)
		return
	}
	// Capability guard (§2.3): skip with reason, never silent pass.
	if len(spec.Requires) > 0 {
		if rep, ok := suite.adapter.(runner.CapabilityReporter); ok {
			caps := rep.Capabilities()
			var missing []string
			for _, req := range spec.Requires {
				found := false
				for _, c := range caps {
					if c == req {
						found = true
						break
					}
				}
				if !found {
					missing = append(missing, req)
				}
			}
			if len(missing) > 0 {
				t.Skipf("target %s lacks capabilities %v", suite.adapter.Name(), missing)
				return
			}
		}
	}
	if spec.SkipReason != "" {
		t.Skip(spec.SkipReason)
		return
	}

	sc := normalizeScenario(spec.Scenario, spec.ID)
	prepareAccounts(&sc, spec.ID, suite.target.RunID, suite.secrets)

	manifest, err := suite.adapter.Provision(context.Background(), suite.target, sc)
	manifestIDs := manifestIDsOf(manifest)
	scenarioEvidence := sanitizeScenario(sc)
	cr := suite.recorder.NewCase(runner.CaseMeta{
		ID:          spec.ID,
		Category:    spec.Category,
		ProfileRef:  spec.ProfileRef,
		Scenario:    scenarioEvidence,
		ManifestIDs: manifestIDs,
	})
	if err != nil {
		cr.SetResult(runner.ResultError, fmt.Errorf("provision: %w", err))
		t.Fatalf("cases.Run %s: provision failed: %v", spec.ID, err)
	}

	s := newSession(t, spec, sc, manifest, cr)

	// Finalize on every exit path — including t.Fatal/panic inside Run —
	// so partial evidence always carries a result (§5.6).
	defer func() {
		result := cr.FinalResult(t.Failed())
		cr.SetResult(result, nil)
	}()

	spec.Run(t, s)
}

// prepareAccounts fills in runner-derived unique emails and passwords
// (§1.3, §4.3): emails defeat the baseline login throttle; passwords are
// conf-<random UUID>, held in runner memory + secrets registry
// only — never serialized to evidence.
func prepareAccounts(sc *runner.ScenarioSpec, caseID, runID string, secrets *runner.Secrets) {
	for i := range sc.Accounts {
		acct := &sc.Accounts[i]
		if acct.Role == "" {
			acct.Role = fmt.Sprintf("account-%d", i+1)
		}
		if acct.Email == "" {
			acct.Email = fmt.Sprintf("%s-%s-%s@example.test",
				sanitizeName(strings.ToLower(caseID)), acct.Role, uuid.NewString()[:6])
		}
		if acct.Password == "" {
			// Stay below bcrypt's 72-byte limit for long case identifiers.
			acct.Password = "conf-" + uuid.NewString()
		}
		secrets.Add(acct.Password, "<redacted:password>")
	}
}

// sanitizeScenario strips secrets from the scenario for evidence (§5.4:
// provisioning passwords never enter the recorder).
func sanitizeScenario(sc runner.ScenarioSpec) any {
	type acct struct {
		Role  string `json:"role"`
		Email string `json:"email,omitempty"`
		Name  string `json:"name,omitempty"`
	}
	type orgMember struct {
		Account string `json:"account"`
		Role    string `json:"role"`
	}
	type org struct {
		Ref     string      `json:"ref"`
		Kind    string      `json:"kind"`
		Members []orgMember `json:"members"`
	}
	type repo struct {
		Ref    string `json:"ref"`
		Org    string `json:"org"`
		ViaAPI bool   `json:"via_api,omitempty"`
	}
	out := struct {
		CaseID    string         `json:"case_id"`
		Accounts  []acct         `json:"accounts"`
		Orgs      []org          `json:"orgs"`
		Repos     []repo         `json:"repos"`
		FeedRows  map[string]int `json:"feed_rows,omitempty"`
		BlobSeeds int            `json:"blob_seeds,omitempty"`
	}{
		CaseID:    sc.CaseID,
		FeedRows:  sc.FeedRows,
		BlobSeeds: len(sc.BlobSeeds),
	}
	for _, a := range sc.Accounts {
		out.Accounts = append(out.Accounts, acct{Role: a.Role, Email: a.Email, Name: a.Name})
	}
	for _, o := range sc.Orgs {
		og := org{Ref: o.Ref, Kind: o.Kind}
		for _, m := range o.Members {
			og.Members = append(og.Members, orgMember{Account: m.Account, Role: m.Role})
		}
		out.Orgs = append(out.Orgs, og)
	}
	for _, r := range sc.Repos {
		out.Repos = append(out.Repos, repo{Ref: r.Ref, Org: r.Org, ViaAPI: r.ViaAPI})
	}
	return out
}

// manifestIDsOf flattens the Manifest into the evidence manifest_ids
// block (§5.2: server-minted IDs captured for reproducibility).
func manifestIDsOf(m *runner.Manifest) map[string]any {
	if m == nil {
		return nil
	}
	return map[string]any{
		"origin":   m.Origin,
		"accounts": m.Accounts,
		"orgs":     m.Orgs,
		"repos":    m.Repos,
		"seeds":    m.Seeds,
	}
}

// globMatch is a minimal path.Match wrapper for --fixture (§5.6).
func pathMatch(pattern, name string) bool {
	ok, err := filepath.Match(pattern, name)
	return err == nil && ok
}
