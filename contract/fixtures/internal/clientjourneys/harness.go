package clientjourneys

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// Harness is the per-case fixture for client journeys: a parallel
// evidence recorder (the same mechanism authlifecycle's webFlow uses for
// its cookie-jar sessions, because the instrumented s.API cannot see
// subprocess traffic), the fault proxy every client is pointed at, the
// harness temp dir that sandboxes all client state, and the
// assert/verdict plumbing.
//
// Evidence layout per case mirrors the web-flow convention:
//
//	<run-dir>/cases/<case-id>.json          — Session API verification leg
//	<run-dir>/cases/<case-id>.client.json   — subprocess + proxied-wire leg
//
// The .client.json file is merged into summary.json by
// runner.Recorder.mergeOrphanCaseFiles exactly like web-flow artifacts;
// divergence verdicts on it synthesize §6.2 records at Finish.
type Harness struct {
	t       *testing.T
	s       *cases.Session
	tempDir string

	rec    *runner.Recorder
	cr     *runner.CaseRecorder
	caseID string
	proxy  *faultProxy
	worst  string   // runner.Result* — mirrors webFlow.worst
	divs   []string // divergence details for t.Logf (mirrors webFlow.divs)
}

// newHarness wires the parallel recorder, proxy, and temp dir. Callers
// must defer h.finish() so the case file is finalized with the tracked
// worst verdict.
func newHarness(t *testing.T, s *cases.Session, tag string) *Harness {
	t.Helper()
	dir := clientJourneyEvidenceDir(t, s)
	rec, err := runner.NewRecorder(dir, s.Secrets)
	if err != nil {
		t.Fatalf("clientjourneys %s: recorder: %v", s.ID, err)
	}
	suffix := "client"
	if tag != "" {
		suffix = tag
	}
	caseID := s.ID + "." + suffix
	cr := rec.NewCase(runner.CaseMeta{
		ID:         caseID,
		Category:   "clientjourneys",
		ProfileRef: s.ProfileRef,
		Scenario: map[string]any{
			"client":      "wip (unchanged compiled binary, subprocess)",
			"server":      "fault-injection loopback proxy -> " + s.Target.Name,
			"isolation":   "per-client HOME/XDG_CONFIG_HOME/XDG_DATA_HOME under harness tempdir",
			"client_repo": clientBinRepo,
		},
	})

	tempDir, err := os.MkdirTemp("", "wip-clientjourneys-")
	if err != nil {
		t.Fatalf("clientjourneys %s: temp dir: %v", s.ID, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })

	proxy, err := newFaultProxy(s.Target.Origin, cr)
	if err != nil {
		t.Fatalf("clientjourneys %s: fault proxy: %v", s.ID, err)
	}
	t.Cleanup(proxy.Close)

	return &Harness{
		t:       t,
		s:       s,
		tempDir: tempDir,
		rec:     rec,
		cr:      cr,
		caseID:  caseID,
		proxy:   proxy,
		worst:   runner.ResultPass,
	}
}

// finish seals the parallel case record (mirrors webFlow.finish).
func (h *Harness) finish() {
	for _, d := range h.divs {
		h.t.Logf("clientjourneys %s: divergence: %s", h.s.ID, d)
	}
	h.cr.SetResult(h.worst, nil)
}

// ServerOrigin is the proxy URL every client must use as its server —
// client traffic only ever reaches the target through it.
func (h *Harness) ServerOrigin() string { return h.proxy.Origin() }

// Secrets returns the run secret registry — tokens harvested from
// client-written credential registries are registered here so §5.4
// redaction covers them in evidence.
func (h *Harness) Secrets() *runner.Secrets { return h.s.Secrets }

// NewClient creates an isolated client identity sandbox.
func (h *Harness) NewClient(name string) *Client { return newClient(h, name) }

// Proxy exposes the fault proxy for assertions and fault arming.
func (h *Harness) Proxy() *faultProxy { return h.proxy }

// track records the worst verdict seen (fail > divergence), mirroring
// webFlow.track.
func (h *Harness) track(verdict, detail string) {
	switch verdict {
	case runner.VerdictFail:
		h.worst = runner.ResultFail
	case runner.VerdictDivergence:
		if h.worst != runner.ResultFail {
			h.worst = runner.ResultDivergence
		}
		h.divs = append(h.divs, detail)
	}
}

// assert records a pass/fail semantic assertion on evidence step seq
// (mirrors webFlow.assert).
func (h *Harness) assert(step int, kind string, expect, observed any, ok bool, detail string) {
	h.t.Helper()
	verdict := runner.VerdictPass
	if !ok {
		verdict = runner.VerdictFail
	}
	h.cr.AddAssert(step, runner.Assert{
		Kind: kind, Expect: expect, Observed: observed, Verdict: verdict, Detail: detail,
	})
	h.track(verdict, detail)
}

// assertContract records a three-way semantic assertion (mirrors
// webFlow.assertContract / cases.Session.AssertContract).
func (h *Harness) assertContract(step int, kind string, expect, observed, contractObserved any, inContract bool, detail string) {
	h.t.Helper()
	verdict := runner.VerdictFail
	if assertEqual(expect, observed) {
		verdict = runner.VerdictPass
	} else if inContract {
		verdict = runner.VerdictDivergence
	}
	h.cr.AddAssert(step, runner.Assert{
		Kind: kind, Expect: expect, Observed: observed, Verdict: verdict, Detail: detail,
	})
	h.track(verdict, detail)
}

// wantStatus asserts a proxied wire call's status with the full
// baseline-pin/contract-envelope three-way model (mirrors
// webFlow.wantStatus; the divergence axis synthesizes §6.2 records via
// mergeOrphanCaseFiles).
func (h *Harness) wantStatus(call wireCall, baseline int, contract cases.StatusMatcher, contractDesc, note string) {
	h.t.Helper()
	observed := call.Status
	verdict := runner.VerdictFail
	var detail string
	switch {
	case baseline > 0 && observed == baseline:
		verdict = runner.VerdictPass
		detail = fmt.Sprintf("status %d == baseline pin %d", observed, baseline)
	case baseline <= 0 && contract.Matches(observed):
		verdict = runner.VerdictPass
		detail = fmt.Sprintf("status %d inside contract envelope (unpinned baseline)", observed)
	case contract.Matches(observed):
		verdict = runner.VerdictDivergence
		detail = fmt.Sprintf("status %d != baseline pin %d but inside contract envelope", observed, baseline)
	default:
		detail = fmt.Sprintf("status %d violates contract (baseline pin %d)", observed, baseline)
	}
	if note != "" {
		detail += " — " + note
	}
	h.cr.AddAssert(call.Seq, runner.Assert{
		Kind:     "status",
		Expect:   map[string]any{"baseline": baseline, "contract": contractDesc},
		Observed: observed,
		Verdict:  verdict,
		Detail:   detail + " (proxied client wire)",
	})
	h.track(verdict, detail)
}

// want2xx / wantExact convenience wrappers (mirror webFlow).
func (h *Harness) want2xx(call wireCall, baseline int, note string) {
	h.wantStatus(call, baseline, cases.StatusClass("2xx"), "2xx", note)
}

func (h *Harness) wantExact(call wireCall, code int, note string) {
	h.wantStatus(call, code, cases.ExactStatus(code), fmt.Sprintf("%d", code), note)
}

// wantExit asserts a client invocation exited with exactly `want`.
// On mismatch it records a fail assert and aborts the case — a journey
// that derails cannot produce meaningful later evidence.
func (h *Harness) wantExit(res *ExecResult, want int, note string) {
	h.t.Helper()
	if res.Err != nil {
		h.t.Fatalf("clientjourneys %s: harness failure: %v", h.s.ID, res.Err)
	}
	ok := res.ExitCode == want
	h.assert(res.Step, "exec", want, res.ExitCode, ok, note)
	if !ok {
		h.t.Fatalf("clientjourneys %s: expected exit %d, got %d (%s)\n--- stdout ---\n%s\n--- stderr ---\n%s",
			h.s.ID, want, res.ExitCode, note, res.Stdout, res.Stderr)
	}
}

// wantExitNonZero asserts a client invocation failed (any nonzero exit)
// — used for probes like post-logout access and the dropped creation.
func (h *Harness) wantExitNonZero(res *ExecResult, note string) {
	h.t.Helper()
	if res.Err != nil {
		h.t.Fatalf("clientjourneys %s: harness failure: %v", h.s.ID, res.Err)
	}
	ok := res.ExitCode != 0
	h.assert(res.Step, "exec", "nonzero", res.ExitCode, ok, note)
	if !ok {
		h.t.Fatalf("clientjourneys %s: expected nonzero exit (%s), got 0\n%s", h.s.ID, note, res.Transcript)
	}
}

// ---------------------------------------------------------------------
// Client binary build (once per test binary)
// ---------------------------------------------------------------------

var (
	clientBuildOnce sync.Once
	clientBinPath   string
	clientBuildDir  string
	clientBuildErr  error
	clientBinRepo   string
	clientBinRev    string
	clientBinDirty  string
)

// pinnedClientRev is the wip revision the journey inventory
// (contract/inventory/wip-client-journeys.md) pins. WIP_CLIENT_REPO
// retargets the source checkout; WIP_CLIENT_REVISION overrides the pin
// for future matter steps.
const pinnedClientRev = "169fbbf3aeb4e16830591050b8007fc1403b6bc3"

func wipClientRepo() string {
	if v := os.Getenv("WIP_CLIENT_REPO"); v != "" {
		return v
	}
	return "/home/beausimensen/Code/wip"
}

func pinnedClientRevision() string {
	if v := os.Getenv("WIP_CLIENT_REVISION"); v != "" {
		return v
	}
	return pinnedClientRev
}

// ensureClientBinary builds `go build ./cmd/wip` from the pinned client
// checkout into a temp dir — never into the checkout (keeps `git status`
// clean) and never into the fixtures module. Cached across cases via
// sync.Once; TestMain removes the dir after the suite.
func ensureClientBinary(t *testing.T) string {
	t.Helper()
	clientBuildOnce.Do(func() {
		repo := wipClientRepo()
		clientBinRepo = repo
		clientBuildDir, clientBuildErr = os.MkdirTemp("", "wip-client-binary-")
		if clientBuildErr != nil {
			return
		}
		clientBinPath = filepath.Join(clientBuildDir, "wip")
		cmd := exec.Command("go", "build", "-o", clientBinPath, "./cmd/wip")
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			clientBuildErr = fmt.Errorf("go build ./cmd/wip in %s: %w\n%s", repo, err, out)
			return
		}
		clientBinRev = gitOut(repo, "rev-parse", "HEAD")
		clientBinDirty = gitOut(repo, "status", "--porcelain")
	})
	if clientBuildErr != nil {
		t.Fatalf("clientjourneys: build wip client: %v", clientBuildErr)
	}
	return clientBinPath
}

func gitOut(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// cleanupClientBuild removes the built binary dir; called from TestMain.
func cleanupClientBuild() {
	if clientBuildDir != "" {
		_ = os.RemoveAll(clientBuildDir)
	}
}

// clientRevisionAssert records which unchanged client binary drove the
// journeys. A revision mismatch is a fail (the journeys are pinned to a
// specific client); a dirty tree is noted in the detail but tolerated —
// the built bytes are what matters and `go build` output is recorded.
func (h *Harness) clientRevisionAssert(step int) {
	want := pinnedClientRevision()
	ok := clientBinRev == want
	detail := fmt.Sprintf("client %s @ %s (want %s; dirty=%q)", clientBinRepo, clientBinRev, want, clientBinDirty)
	h.assert(step, "client-revision", want, clientBinRev, ok, detail)
}

// ---------------------------------------------------------------------
// Evidence run-dir resolution (mirrors authlifecycle webFlowEvidenceDir,
// plus an --evidence-dir override fast path)
// ---------------------------------------------------------------------

func clientJourneyEvidenceDir(t *testing.T, s *cases.Session) string {
	t.Helper()
	// --evidence-dir override: resolve exactly as cases.resolveRunDir did
	// (same process cwd → same filepath.Abs result).
	if f := flag.Lookup("evidence-dir"); f != nil {
		if v := f.Value.String(); v != "" {
			if abs, err := filepath.Abs(v); err == nil {
				return abs
			}
			return v
		}
	}
	if root, err := runner.ModuleRoot(); err == nil {
		id := s.Target.RunID
		if len(id) > 8 {
			id = id[len(id)-8:]
		}
		pattern := filepath.Join(root, "..", "evidence", "runs", "*-"+sanitizeName(s.Target.Name)+"-"+id)
		if matches, _ := filepath.Glob(pattern); len(matches) > 0 {
			sort.Slice(matches, func(i, j int) bool {
				mi, _ := os.Stat(matches[i])
				mj, _ := os.Stat(matches[j])
				if mi == nil || mj == nil {
					return matches[i] < matches[j]
				}
				return mi.ModTime().After(mj.ModTime())
			})
			return matches[0]
		}
	}
	dir, err := os.MkdirTemp("", "clientjourneys-evidence-")
	if err != nil {
		t.Fatalf("clientjourneys %s: evidence dir: %v", s.ID, err)
	}
	t.Logf("clientjourneys %s: run evidence dir not found; evidence under %s (outside run dir — not merged into summary)", s.ID, dir)
	return dir
}

// sanitizeName mirrors cases.sanitizeName (private there).
func sanitizeName(v string) string {
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// assertEqual mirrors the cases package's equality used by
// AssertContract (webFlow does the same).
func assertEqual(a, b any) bool {
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}
