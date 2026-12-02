package runner

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Evidence schemas (§5.2, §5.3, §4.5).
const (
	EvidenceSchema       = "wip-conformance-evidence/v1"
	CaseSchema           = "wip-conformance-case/v1"
	RedactionPolicy      = "wip-conformance-redaction/v1"
	inlineBodyLimit      = 64 * 1024 // §5.3: bodies ≤64 KiB inline, else captures/
	blobContentTypeParts = "application/octet-stream"
)

// Case results (§5.3, §6.1).
const (
	ResultPass       = "pass"
	ResultDivergence = "divergence"
	ResultFail       = "fail"
	ResultError      = "error"
	ResultSkipped    = "skipped"
)

// Assert verdicts (§6.1 three-way model).
const (
	VerdictPass       = "pass"
	VerdictDivergence = "divergence"
	VerdictFail       = "fail"
	VerdictError      = "error"
)

// Run verdicts (§6.3).
const (
	RunPass       = "PASS"
	RunDivergent  = "DIVERGENT"
	RunIncomplete = "INCOMPLETE"
	RunFail       = "FAIL"
)

// Divergence statuses (§6.2). The runner only ever writes "open";
// disposition is an investigator act, never automated.
const (
	DivOpen               = "open"
	DivInvestigated       = "investigated"
	DivAcceptedDivergence = "accepted-divergence"
	DivResolvedAsDefect   = "resolved-as-defect"
	DivFixtureBug         = "fixture-bug"
)

// Assert is one recorded assertion on a step (§5.3, §6.1). Expect carries
// the two expectations — baseline pin and contract envelope — in whatever
// shape the assertion kind uses.
type Assert struct {
	Kind     string `json:"kind"`
	Expect   any    `json:"expect,omitempty"`
	Observed any    `json:"observed,omitempty"`
	Verdict  string `json:"verdict"`
	Detail   string `json:"detail,omitempty"`
}

// Message is one recorded HTTP message (§5.3). Headers are lowercase-name
// → values, already redacted per §5.4. BodySHA256/BodyBytes always describe
// the WIRE bytes, computed before redaction; the stored artifact
// (BodyB64 inline or BodyFile under captures/) holds the redacted bytes.
type Message struct {
	Headers     map[string][]string `json:"headers"`
	CookieNames []string            `json:"cookie_names,omitempty"`
	BodyB64     string              `json:"body_b64,omitempty"`
	BodyFile    string              `json:"body_file,omitempty"`
	BodySHA256  string              `json:"body_sha256"`
	BodyBytes   int                 `json:"body_bytes"`
}

// Step is one recorded request/response exchange (§5.3).
type Step struct {
	Seq                 int      `json:"seq"`
	Method              string   `json:"method"`
	Path                string   `json:"path"`
	Request             Message  `json:"request"`
	Response            *Message `json:"response,omitempty"`
	Error               string   `json:"error,omitempty"`
	Asserts             []Assert `json:"asserts,omitempty"`
	RedactionProjection bool     `json:"redaction_projection,omitempty"`
}

// CaseRecord is cases/<case-id>.json (schema wip-conformance-case/v1, §5.3).
type CaseRecord struct {
	Schema      string         `json:"schema"`
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	ProfileRef  string         `json:"profile_ref"`
	Result      string         `json:"result"`
	DurationMs  int64          `json:"duration_ms"`
	Scenario    any            `json:"scenario,omitempty"`
	Steps       []Step         `json:"steps"`
	ManifestIDs map[string]any `json:"manifest_ids,omitempty"`
	Error       string         `json:"error,omitempty"`
}

// Exchange is the raw material for one recorded step — built by the
// instrumented client from a real HTTP exchange.
type Exchange struct {
	Method         string
	Path           string // path + query, no scheme/host
	RequestHeader  http.Header
	RequestBody    []byte
	RequestCT      string // Content-Type of the request body ("" if none)
	Response       *http.Response
	ResponseBody   []byte
	ResponseCT     string
	TransportError error
}

// Recorder owns one run's evidence directory (§5.1). It is safe for the
// sequential case flow the suite uses; per-case flushers serialize writes.
type Recorder struct {
	dir      string
	secrets  *Secrets
	mu       sync.Mutex
	cases    []*CaseRecord
	caseByID map[string]*CaseRecorder
	divs     []Divergence
	captureN int
}

// NewRecorder creates the run evidence directory layout (§5.1).
func NewRecorder(runDir string, secrets *Secrets) (*Recorder, error) {
	for _, sub := range []string{"cases", "captures"} {
		if err := os.MkdirAll(filepath.Join(runDir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	return &Recorder{
		dir:      runDir,
		secrets:  secrets,
		caseByID: map[string]*CaseRecorder{},
	}, nil
}

// Dir returns the run directory.
func (r *Recorder) Dir() string { return r.dir }

// Secrets exposes the run secret registry (for client auto-registration).
func (r *Recorder) Secrets() *Secrets { return r.secrets }

// CaseMeta identifies a case for evidence (§4.3).
type CaseMeta struct {
	ID         string
	Category   string
	ProfileRef string
	// Scenario is the sanitized scenario view (no passwords) recorded in
	// run.json (§5.2).
	Scenario any
	// ManifestIDs captures server-minted IDs for reproducibility (§5.2).
	ManifestIDs map[string]any
}

// NewCase opens incremental evidence recording for one case (§5.6 step 3:
// flush per step so a panic still leaves partial evidence).
func (r *Recorder) NewCase(meta CaseMeta) *CaseRecorder {
	cr := &CaseRecorder{
		rec:       r,
		meta:      meta,
		result:    ResultPass,
		startedAt: time.Now(),
		caseFile:  filepath.Join(r.dir, "cases", sanitizeFilename(meta.ID)+".json"),
	}
	cr.record = &CaseRecord{
		Schema:      CaseSchema,
		ID:          meta.ID,
		Category:    meta.Category,
		ProfileRef:  meta.ProfileRef,
		Result:      ResultPass,
		Scenario:    meta.Scenario,
		ManifestIDs: meta.ManifestIDs,
	}
	r.mu.Lock()
	r.caseByID[meta.ID] = cr
	r.cases = append(r.cases, cr.record)
	r.mu.Unlock()
	cr.flush()
	return cr
}

// CaseRecorder records one case's steps and assertions.
type CaseRecorder struct {
	rec       *Recorder
	meta      CaseMeta
	record    *CaseRecord
	result    string
	startedAt time.Time
	caseFile  string
	// saw* accumulate the worst verdicts seen (§6.1) for FinalResult.
	sawFail       bool
	sawDivergence bool
	sawError      bool
}

// sanitizeFilename makes a case ID safe as a filename component.
func sanitizeFilename(id string) string {
	return strings.NewReplacer("/", "_", "\\", "_", " ", "_").Replace(id)
}

// CaseFileName exposes the on-disk case filename for evidence_refs.
func CaseFileName(id string) string { return sanitizeFilename(id) + ".json" }

// RecordExchange appends one step to the case record, applies §5.4
// redaction, writes any oversized body to captures/, and flushes the case
// file. It returns the step sequence number.
func (c *CaseRecorder) RecordExchange(x Exchange) int {
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	c.rec.captureN++
	step := Step{
		Seq:    len(c.record.Steps) + 1,
		Method: x.Method,
		Path:   x.Path,
	}
	var projection bool
	step.Request, projection = c.rec.message(x.RequestHeader, x.RequestBody, x.RequestCT, "req")
	if x.TransportError != nil {
		step.Error = x.TransportError.Error()
	} else if x.Response != nil {
		var respProjection bool
		m, respProjection := c.rec.message(x.Response.Header, x.ResponseBody, x.ResponseCT, "resp")
		projection = projection || respProjection
		step.Response = &m
	}
	step.RedactionProjection = projection
	if x.TransportError != nil {
		c.sawError = true
	}
	c.record.Steps = append(c.record.Steps, step)
	c.flushLocked()
	return step.Seq
}

// message redacts and stores one HTTP message body per §5.3/§5.4. It
// returns the recorded message and whether a parsed-redacted JSON
// projection was needed (§5.4 fidelity caveat).
func (r *Recorder) message(header http.Header, body []byte, contentType string, dir string) (Message, bool) {
	m := Message{
		Headers:    redactHeaders(header, r.secrets),
		BodySHA256: sha256Hex(body),
		BodyBytes:  len(body),
	}
	if cn := cookieNames(header); len(cn) > 0 {
		m.CookieNames = cn
	}
	if len(body) == 0 {
		return m, false
	}
	stored, projection := r.secrets.redactBody(body, contentType)
	// Blob bodies and oversized bodies always go to captures/ (§5.3).
	isBlob := strings.Contains(strings.ToLower(contentType), blobContentTypeParts)
	if isBlob || len(stored) > inlineBodyLimit {
		// captureN guarantees uniqueness across cases sharing seq numbers.
		name := fmt.Sprintf("cap-%06d-%s.bin", r.captureN, dir)
		if err := os.WriteFile(filepath.Join(r.dir, "captures", name), stored, 0o644); err == nil {
			m.BodyFile = "captures/" + name
		} else {
			// Fall back to inline rather than lose the body.
			m.BodyB64 = base64.StdEncoding.EncodeToString(stored)
		}
	} else {
		m.BodyB64 = base64.StdEncoding.EncodeToString(stored)
	}
	return m, projection
}

// AddAssert attaches an assertion verdict to a step (§5.3, §6.1).
func (c *CaseRecorder) AddAssert(stepSeq int, a Assert) {
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	for i := range c.record.Steps {
		if c.record.Steps[i].Seq == stepSeq {
			c.record.Steps[i].Asserts = append(c.record.Steps[i].Asserts, a)
			break
		}
	}
	switch a.Verdict {
	case VerdictFail:
		c.result = ResultFail
		c.sawFail = true
	case VerdictDivergence:
		c.sawDivergence = true
		if c.result != ResultFail {
			c.result = ResultDivergence
		}
	case VerdictError:
		c.sawError = true
		if c.result == ResultPass {
			c.result = ResultError
		}
	}
	c.flushLocked()
}

// FinalResult computes the case's terminal result from recorded verdicts
// (§6.1 precedence: fail > divergence > error > pass). tFailed marks a
// harness/test failure that produced no contract verdict — an error
// outcome, never a contract verdict.
func (c *CaseRecorder) FinalResult(tFailed bool) string {
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	if c.record.Result == ResultSkipped || c.record.Result == ResultError && c.record.Error != "" {
		// An explicitly-set terminal result (e.g. provision failure) wins.
		return c.record.Result
	}
	if c.sawFail {
		return ResultFail
	}
	if c.sawDivergence {
		return ResultDivergence
	}
	if c.sawError || tFailed {
		return ResultError
	}
	return ResultPass
}

// SetResult records the case's terminal result (§5.3) and finishes the
// record. result must be one of the Result* constants.
func (c *CaseRecorder) SetResult(result string, err error) {
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	c.record.DurationMs = time.Since(c.startedAt).Milliseconds()
	if err != nil {
		c.record.Error = err.Error()
	}
	switch result {
	case ResultPass, ResultDivergence, ResultFail, ResultError, ResultSkipped:
		c.record.Result = result
	default:
		c.record.Result = ResultError
	}
	c.flushLocked()
}

// Record is the in-progress case record (for run.json rollup).
func (c *CaseRecorder) Record() *CaseRecord { return c.record }

// flush writes the case file (called with rec.mu held or not — it locks
// itself for the file write only).
func (c *CaseRecorder) flush() {
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	c.flushLocked()
}

func (c *CaseRecorder) flushLocked() {
	data, err := json.MarshalIndent(c.record, "", "  ")
	if err != nil {
		return
	}
	tmp := c.caseFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, c.caseFile)
	}
}

// AddDivergence records a §6.2 divergence. The runner only ever creates
// "open" records; disposition is an investigator act.
func (r *Recorder) AddDivergence(d Divergence) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d.ID == "" {
		d.ID = fmt.Sprintf("div-%s-%03d", time.Now().UTC().Format("20060102T150405Z"), len(r.divs)+1)
	}
	if d.Status == "" {
		d.Status = DivOpen
	}
	if d.UpdatedAt == "" {
		d.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	r.divs = append(r.divs, d)
}

// Divergence is the §6.2 record embedded per-case and aggregated in
// divergences.json.
type Divergence struct {
	ID           string   `json:"id"`
	Case         string   `json:"case"`
	Step         int      `json:"step"`
	ProfileRef   string   `json:"profile_ref"`
	Expectation  any      `json:"expectation"`
	Observed     any      `json:"observed"`
	Status       string   `json:"status"`
	Notes        string   `json:"notes,omitempty"`
	EvidenceRefs []string `json:"evidence_refs,omitempty"`
	Investigator string   `json:"investigator,omitempty"`
	UpdatedAt    string   `json:"updated_at"`
}

// SuiteInfo is the suite block of run.json (§5.2).
type SuiteInfo struct {
	Name              string `json:"name"`
	GitRevision       string `json:"git_revision"`
	FixtureSetVersion string `json:"fixture_set_version"`
	GoVersion         string `json:"go_version"`
}

// RunEnvironment is the environment block of run.json (§5.2).
type RunEnvironment struct {
	OS         string            `json:"os"`
	Arch       string            `json:"arch"`
	EnvWrapper string            `json:"env_wrapper,omitempty"`
	CloudPath  string            `json:"wip_cloud_path,omitempty"`
	Extra      map[string]string `json:"extra,omitempty"`
}

// CaseSummary is one entry of run.json's cases[] (§5.2).
type CaseSummary struct {
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	ProfileRef  string         `json:"profile_ref"`
	Scenario    any            `json:"scenario,omitempty"`
	Result      string         `json:"result"`
	DurationMs  int64          `json:"duration_ms"`
	ManifestIDs map[string]any `json:"manifest_ids,omitempty"`
}

// runJSON is the §5.2 run manifest.
type runJSON struct {
	Schema        string         `json:"schema"`
	RunID         string         `json:"run_id"`
	StartedAt     string         `json:"started_at"`
	FinishedAt    string         `json:"finished_at"`
	DurationMs    int64          `json:"duration_ms"`
	SecretsPolicy string         `json:"secrets_policy"`
	Suite         SuiteInfo      `json:"suite"`
	Target        *Target        `json:"target"`
	Environment   RunEnvironment `json:"environment"`
	Cases         []CaseSummary  `json:"cases"`
	StartError    string         `json:"start_error,omitempty"`
}

// summaryJSON is the §6.3 rollup.
type summaryJSON struct {
	Schema      string        `json:"schema"`
	RunID       string        `json:"run_id"`
	Verdict     string        `json:"verdict"`
	SecretsLeak bool          `json:"secrets_leak"`
	FinishedAt  string        `json:"finished_at"`
	Cases       []CaseSummary `json:"cases"`
	Divergences int           `json:"open_divergences"`
	StartError  string        `json:"start_error,omitempty"`
}

// Finish writes run.json, summary.json, divergences.json, runs the §5.4
// recursive secret scan (including captures/), and returns the §6.3
// verdict. It is called once per run after m.Run() completes — including
// on Start failure, where target may be nil and Cases may be empty (§6.3:
// a run that cannot start is still evidence).
func (r *Recorder) Finish(runID string, target *Target, suite SuiteInfo, env RunEnvironment, startedAt time.Time, runErr error) string {
	finishedAt := time.Now().UTC()

	// Fold in case records written by parallel evidence recorders sharing
	// this run dir but never registered on this Recorder (e.g. the
	// authlifecycle web-flow's cookie-jar sessions). Their results join
	// the rollup and divergence-verdict asserts synthesize §6.2 records.
	r.mergeOrphanCaseFiles()

	r.mu.Lock()
	cases := make([]CaseSummary, 0, len(r.cases))
	for _, rec := range r.cases {
		cases = append(cases, CaseSummary{
			ID:          rec.ID,
			Category:    rec.Category,
			ProfileRef:  rec.ProfileRef,
			Scenario:    rec.Scenario,
			Result:      rec.Result,
			DurationMs:  rec.DurationMs,
			ManifestIDs: rec.ManifestIDs,
		})
	}
	divergences := append([]Divergence(nil), r.divs...)
	r.mu.Unlock()

	// §5.4 self-check: scan the whole run dir, captures/ included, for the
	// run's actual secret values and credential patterns.
	leak := r.secretScan()

	verdict := ComputeVerdict(cases, divergences, leak)
	// A run-level start/provisioning failure is an environment outcome:
	// it can never yield PASS, but it is not a contract verdict (§6.3).
	var startErr string
	if runErr != nil {
		startErr = runErr.Error()
		if verdict == RunPass {
			verdict = RunIncomplete
		}
	}

	run := runJSON{
		Schema:        EvidenceSchema,
		RunID:         runID,
		StartedAt:     startedAt.UTC().Format(time.RFC3339),
		FinishedAt:    finishedAt.Format(time.RFC3339),
		DurationMs:    finishedAt.Sub(startedAt).Milliseconds(),
		SecretsPolicy: RedactionPolicy,
		Suite:         suite,
		Target:        target,
		Environment:   env,
		Cases:         cases,
		StartError:    startErr,
	}
	summary := summaryJSON{
		Schema:      "wip-conformance-summary/v1",
		RunID:       runID,
		Verdict:     verdict,
		SecretsLeak: leak,
		FinishedAt:  finishedAt.Format(time.RFC3339),
		Cases:       cases,
		StartError:  startErr,
	}
	for _, d := range divergences {
		if d.Status == DivOpen || d.Status == DivInvestigated {
			summary.Divergences++
		}
	}

	writeJSON(filepath.Join(r.dir, "run.json"), run)
	writeJSON(filepath.Join(r.dir, "summary.json"), summary)
	writeJSON(filepath.Join(r.dir, "divergences.json"), map[string]any{
		"schema":      "wip-conformance-divergences/v1",
		"divergences": divergences,
	})
	return verdict
}

// mergeOrphanCaseFiles scans cases/ for case records this Recorder does
// not know about and folds them into r.cases/r.divs. Parallel recorders
// (created via NewRecorder on the same run dir) flush their own
// cases/<id>.json files but have no path into this Recorder's Finish —
// without the merge their results and divergences would be invisible to
// summary.json, divergences.json and the §6.3 verdict.
func (r *Recorder) mergeOrphanCaseFiles() {
	entries, err := filepath.Glob(filepath.Join(r.dir, "cases", "*.json"))
	if err != nil {
		return
	}
	for _, path := range entries {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec CaseRecord
		if err := json.Unmarshal(data, &rec); err != nil || rec.Schema != CaseSchema || rec.ID == "" {
			continue
		}
		r.mu.Lock()
		_, known := r.caseByID[rec.ID]
		if !known {
			for _, existing := range r.cases {
				if existing != nil && existing.ID == rec.ID {
					known = true
					break
				}
			}
		}
		if !known {
			r.cases = append(r.cases, &rec)
		}
		r.mu.Unlock()
		if known {
			continue
		}
		for _, step := range rec.Steps {
			for _, a := range step.Asserts {
				if a.Verdict != VerdictDivergence {
					continue
				}
				r.AddDivergence(Divergence{
					Case:         rec.ID,
					Step:         step.Seq,
					ProfileRef:   rec.ProfileRef,
					Expectation:  a.Expect,
					Observed:     a.Observed,
					Status:       DivOpen,
					Notes:        a.Detail,
					EvidenceRefs: []string{fmt.Sprintf("cases/%s#steps[%d]", CaseFileName(rec.ID), step.Seq)},
				})
			}
		}
	}
}

// ComputeVerdict applies the §6.3 phase-exit gate.
func ComputeVerdict(cases []CaseSummary, divergences []Divergence, secretsLeak bool) string {
	if secretsLeak {
		return RunFail
	}
	anyFail, anyError, anyDivergence := false, false, false
	for _, c := range cases {
		switch c.Result {
		case ResultFail:
			anyFail = true
		case ResultDivergence:
			anyDivergence = true
		case ResultError:
			anyError = true
		}
	}
	for _, d := range divergences {
		if d.Status == DivOpen || d.Status == DivInvestigated {
			anyDivergence = true
		}
	}
	switch {
	case anyFail:
		return RunFail
	case anyDivergence:
		return RunDivergent
	case anyError:
		return RunIncomplete
	default:
		return RunPass
	}
}

func writeJSON(path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, append(data, '\n'), 0o644)
}

// ---------------------------------------------------------------------------
// Header redaction (§5.4)
// ---------------------------------------------------------------------------

// redactHeaders applies the §5.4 header rules and auto-registers any
// credential values it sees (bearer tokens, XSRF values, cookie values) so
// the substitution set and final scan cover them.
func redactHeaders(h http.Header, secrets *Secrets) map[string][]string {
	out := make(map[string][]string, len(h))
	for k, vals := range h {
		lk := strings.ToLower(k)
		switch lk {
		case "authorization":
			out[lk] = []string{"<redacted:bearer>"}
			for _, v := range vals {
				if tok, ok := strings.CutPrefix(v, "Bearer "); ok {
					secrets.Add(strings.TrimSpace(tok), "<redacted:bearer>")
				}
			}
		case "cookie":
			out[lk] = []string{"<redacted:cookies>"}
			for _, v := range vals {
				for _, pair := range strings.Split(v, ";") {
					if _, val, found := strings.Cut(strings.TrimSpace(pair), "="); found {
						secrets.Add(strings.TrimSpace(val), "<redacted:cookie>")
					}
				}
			}
		case "x-xsrf-token":
			out[lk] = []string{"<redacted:xsrf>"}
			for _, v := range vals {
				secrets.Add(v, "<redacted:xsrf>")
			}
		case "set-cookie":
			out[lk] = redactSetCookie(vals, secrets)
		default:
			cp := make([]string, len(vals))
			copy(cp, vals)
			out[lk] = cp
		}
	}
	return out
}

// cookieNames extracts the names from a Cookie header for evidence (§5.4:
// "cookie_names: [...]" — XSRF-TOKEN presence is contract-relevant).
func cookieNames(h http.Header) []string {
	var names []string
	for _, v := range h.Values("Cookie") {
		for _, pair := range strings.Split(v, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			name, _, _ := strings.Cut(pair, "=")
			names = append(names, strings.TrimSpace(name))
		}
	}
	return names
}

// redactSetCookie rewrites each Set-Cookie value as
// "name=<redacted>; <attributes kept>" (§5.4) and registers the cookie
// value as a secret.
func redactSetCookie(vals []string, secrets *Secrets) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		parts := strings.Split(v, ";")
		nameValue := strings.TrimSpace(parts[0])
		name, value, found := strings.Cut(nameValue, "=")
		if !found {
			out = append(out, v)
			continue
		}
		marker := "<redacted:cookie>"
		if strings.EqualFold(strings.TrimSpace(name), "XSRF-TOKEN") {
			marker = "<redacted:xsrf>"
		}
		secrets.Add(value, marker)
		redacted := strings.TrimSpace(name) + "=<redacted>"
		if len(parts) > 1 {
			redacted += ";" + strings.Join(parts[1:], ";")
		}
		out = append(out, redacted)
	}
	return out
}

func sha256Hex(b []byte) string {
	return SHA256Hex(b)
}

// SHA256Hex exposes the lowercase-hex digest used in evidence for callers
// outside the package (e.g. cases' byte-equality asserts).
func SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// §5.4 self-check: recursive secret scan
// ---------------------------------------------------------------------------

var (
	bearerPattern = regexp.MustCompile(`Bearer [A-Za-z0-9._~+/=-]{8,}`)
	xsrfPattern   = regexp.MustCompile(`XSRF-TOKEN=[A-Za-z0-9%._~=-]{8,}`)
)

// secretScan walks the run directory recursively — captures/ included —
// and reports whether any known secret value or credential pattern survives
// in the written evidence (§5.4). A hit invalidates the run as evidence.
func (r *Recorder) secretScan() bool {
	secrets := r.secrets.values()
	// Only values long enough to be meaningful credentials are scanned;
	// shorter substitutions are over-redaction guards, not leak signals.
	scanSecrets := secrets[:0]
	for _, v := range secrets {
		if len(v) >= 8 {
			scanSecrets = append(scanSecrets, v)
		}
	}
	leak := false
	_ = filepath.WalkDir(r.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 64<<20 {
			return nil // skip absurdly large files rather than fail the scan
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, s := range scanSecrets {
			if bytes.Contains(data, []byte(s)) {
				leak = true
				return filepath.SkipAll
			}
		}
		if bearerPattern.Match(data) || xsrfPattern.Match(data) {
			leak = true
			return filepath.SkipAll
		}
		return nil
	})
	return leak
}
