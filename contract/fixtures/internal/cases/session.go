package cases

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// Session is the per-case execution context (§4.2): the provisioned
// manifest, the runner-derived credentials (memory only), the instrumented
// web (cookie-jar) and api (bearer, jarless) clients, and the assertion
// helpers. Every HTTP exchange is recorded into the case evidence.
type Session struct {
	t          *testing.T
	ID         string
	ProfileRef string

	Target   *runner.Target
	Adapter  runner.Adapter
	Manifest *runner.Manifest
	Scenario runner.ScenarioSpec
	Secrets  *runner.Secrets
	Loader   *DataLoader
	recorder *runner.Recorder
	cr       *runner.CaseRecorder

	web       *runner.Client // session cookie jar — login/J1 flow
	api       *runner.Client // bearer, jarless — the client under test
	jar       http.CookieJar
	passwords map[string]string

	// pairings maps repo role-ref → installation_id once Pair() has bound
	// an origin (POST /origins). UploadChanges requires it.
	pairings map[string]string

	lastMu   sync.Mutex
	last     *runner.Result
	lastStep int
}

func newSession(t *testing.T, spec Spec, sc runner.ScenarioSpec, manifest *runner.Manifest, cr *runner.CaseRecorder) *Session {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cases %s: cookie jar: %v", spec.ID, err)
	}
	s := &Session{
		t:          t,
		ID:         spec.ID,
		ProfileRef: spec.ProfileRef,
		Target:     suite.target,
		Adapter:    suite.adapter,
		Manifest:   manifest,
		Scenario:   sc,
		Secrets:    suite.secrets,
		Loader:     suite.data,
		recorder:   suite.recorder,
		cr:         cr,
		jar:        jar,
		passwords:  map[string]string{},
		pairings:   map[string]string{},
	}
	for _, a := range sc.Accounts {
		s.passwords[a.Role] = a.Password
	}
	s.web = runner.NewRecordedClient(0, jar, cr, suite.secrets)
	s.api = runner.NewRecordedClient(0, nil, cr, suite.secrets)
	return s
}

// ---------------------------------------------------------------------------
// Fixture data (§4.4)
// ---------------------------------------------------------------------------

// Data loads a versioned fixture file as raw []byte — no trimming, no
// re-encode, because source byte-exactness is the contract (§4.4, §6.7).
// path may be "source/x.src.json" or a "gen:<spec>" generator reference.
func (s *Session) Data(version, path string) []byte {
	s.t.Helper()
	raw, err := s.Loader.Load(version, path)
	if err != nil {
		s.t.Fatalf("cases %s: data %s/%s: %v", s.ID, version, path, err)
	}
	return raw
}

// Gen produces deterministic generator bytes (§4.4): zero-filled:N,
// sha256-chain:N, random:SEED:N.
func (s *Session) Gen(spec string) []byte {
	s.t.Helper()
	raw, err := Generate(spec)
	if err != nil {
		s.t.Fatalf("cases %s: generator %q: %v", s.ID, spec, err)
	}
	return raw
}

// SourceDocument loads a source fixture and substitutes the pairing
// placeholders fixtures carry: {{installation_id}} (the uuid Pair bound),
// {{group_id}}, {{source_repo_id}}, {{subject}} — fresh ULIDs/UUIDs unless
// the fixture pinned them literally. The result is upload-ready source
// bytes; byte-exactness is preserved because substitution happens before
// the bytes ever reach the wire.
func (s *Session) SourceDocument(version, path, installationID string) []byte {
	s.t.Helper()
	raw := s.Data(version, path)
	out := raw
	repl := func(token, val string) {
		out = bytes.ReplaceAll(out, []byte(token), []byte(val))
	}
	repl("{{installation_id}}", installationID)
	repl("{{group_id}}", NewULID())
	repl("{{source_repo_id}}", NewULID())
	repl("{{subject}}", NewULID())
	return out
}

// ---------------------------------------------------------------------------
// Credentials / manifest accessors
// ---------------------------------------------------------------------------

// Password returns the runner-derived password for an account role-ref
// (memory only — never serialized to evidence, §1.3/§5.4).
func (s *Session) Password(role string) string {
	s.t.Helper()
	pw, ok := s.passwords[role]
	if !ok {
		s.t.Fatalf("cases %s: no password for account role %q", s.ID, role)
	}
	return pw
}

// Account returns the manifest entry for an account role-ref.
func (s *Session) Account(role string) runner.AccountEntry {
	s.t.Helper()
	acct, ok := s.Manifest.Accounts[role]
	if !ok {
		s.t.Fatalf("cases %s: no account %q in manifest", s.ID, role)
	}
	return acct
}

// orgID resolves an org role-ref: a shared OrgSpec.Ref or an account
// role-ref meaning that account's personal organization (§2.1).
func (s *Session) orgID(orgRef string) (string, error) {
	if org, ok := s.Manifest.Orgs[orgRef]; ok && org.ID != "" {
		return org.ID, nil
	}
	if acct, ok := s.Manifest.Accounts[orgRef]; ok && acct.PersonalOrgID != "" {
		return acct.PersonalOrgID, nil
	}
	return "", fmt.Errorf("cases %s: unknown org ref %q", s.ID, orgRef)
}

// RepoPath resolves a repo role-ref to its API path. The owning org comes
// from the manifest's recorded org ref (RepoSpec.Org), so callers never
// repeat it. Errors when the repo is ViaAPI and not yet captured.
func (s *Session) RepoPath(repoRef string) (string, error) {
	s.t.Helper()
	repo, ok := s.Manifest.Repos[repoRef]
	if !ok {
		return "", fmt.Errorf("cases %s: unknown repo ref %q", s.ID, repoRef)
	}
	if repo.ID == "" {
		return "", fmt.Errorf("cases %s: repo %q has no server ID (ViaAPI not yet captured)", s.ID, repoRef)
	}
	orgID, err := s.orgID(repo.Org)
	if err != nil {
		return "", err
	}
	return "/api/organizations/" + orgID + "/repos/" + repo.ID, nil
}

// RepoPathIn resolves (orgRef, repoRef) explicitly — for cases exercising
// cross-org addressing where the manifest's recorded org is not the path org.
func (s *Session) RepoPathIn(orgRef, repoRef string) (string, error) {
	s.t.Helper()
	repo, ok := s.Manifest.Repos[repoRef]
	if !ok {
		return "", fmt.Errorf("cases %s: unknown repo ref %q", s.ID, repoRef)
	}
	if repo.ID == "" {
		return "", fmt.Errorf("cases %s: repo %q has no server ID (ViaAPI not yet captured)", s.ID, repoRef)
	}
	orgID, err := s.orgID(orgRef)
	if err != nil {
		return "", err
	}
	return "/api/organizations/" + orgID + "/repos/" + repo.ID, nil
}

// OrgPath resolves an org role-ref to its API path.
func (s *Session) OrgPath(orgRef string) (string, error) {
	s.t.Helper()
	orgID, err := s.orgID(orgRef)
	if err != nil {
		return "", err
	}
	return "/api/organizations/" + orgID, nil
}

// ---------------------------------------------------------------------------
// Transport helpers — every call is recorded as a step (§5.3)
// ---------------------------------------------------------------------------

// do builds and records one exchange. web selects the cookie-jar client
// (with XSRF echo, §0.1 of the client spec); otherwise the jarless api
// client is used. bearer, when non-empty, sets Authorization: Bearer.
func (s *Session) do(client *runner.Client, method, path, bearer string, body []byte, contentType string, web bool, headers ...http.Header) *runner.Result {
	s.t.Helper()
	u := s.Target.Origin + path
	req, err := http.NewRequest(method, u, nil)
	if err != nil {
		s.t.Fatalf("cases %s: build %s %s: %v", s.ID, method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		ct := contentType
		if ct == "" {
			ct = "application/json"
		}
		req.Header.Set("Content-Type", ct)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if web {
		if xsrf := s.xsrfToken(); xsrf != "" {
			req.Header.Set("X-XSRF-TOKEN", xsrf)
		}
	}
	for _, extra := range headers {
		for key, values := range extra {
			req.Header[key] = append([]string(nil), values...)
		}
	}
	res := client.Do(req, body)
	s.lastMu.Lock()
	s.last = res
	s.lastStep = res.Step
	s.lastMu.Unlock()
	return res
}

// xsrfToken echoes the jar's XSRF-TOKEN cookie, percent-decoded, exactly as
// the real client does (internal/verbs/sync/auth.go:171-181).
func (s *Session) xsrfToken() string {
	u, err := url.Parse(s.Target.Origin)
	if err != nil {
		return ""
	}
	for _, c := range s.jar.Cookies(u) {
		if c.Name == "XSRF-TOKEN" {
			if v, err := url.QueryUnescape(c.Value); err == nil {
				return v
			}
			return c.Value
		}
	}
	return ""
}

// JSON marshals v (nil → no body) and issues the request on the api client.
func (s *Session) JSON(method, path, bearer string, v any, headers ...http.Header) *runner.Result {
	s.t.Helper()
	var body []byte
	if v != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			s.t.Fatalf("cases %s: marshal %s %s body: %v", s.ID, method, path, err)
		}
		body = raw
	}
	return s.do(s.api, method, path, bearer, body, "application/json", false, headers...)
}

// Raw issues a request with verbatim bytes on the api client — blob PUTs
// and non-JSON payloads.
func (s *Session) Raw(method, path, bearer string, body []byte, contentType string) *runner.Result {
	s.t.Helper()
	return s.do(s.api, method, path, bearer, body, contentType, false)
}

// API is the generic recorded call cases use for reads and negative
// probes. body is marshaled as JSON when non-nil.
func (s *Session) API(method, path, bearer string, body any) *runner.Result {
	return s.JSON(method, path, bearer, body)
}

// Last returns the most recent exchange result.
func (s *Session) Last() *runner.Result {
	s.lastMu.Lock()
	defer s.lastMu.Unlock()
	return s.last
}

// LastStep returns the evidence seq of the most recent exchange.
func (s *Session) LastStep() int {
	s.lastMu.Lock()
	defer s.lastMu.Unlock()
	return s.lastStep
}

// DecodeJSON parses res.Body into v; fails the test on transport error or
// invalid JSON (a harness-level problem, not a contract verdict).
func (s *Session) DecodeJSON(res *runner.Result, v any) {
	s.t.Helper()
	if res == nil || res.Err != nil {
		s.t.Fatalf("cases %s: no response to decode (transport error)", s.ID)
	}
	if err := json.Unmarshal(res.Body, v); err != nil {
		s.t.Fatalf("cases %s: decode %s response: %v (body: %.400s)", s.ID, res.Header.Get("Content-Type"), err, res.Body)
	}
}

// ---------------------------------------------------------------------------
// J1: login → bearer token (profile §3 auth flow, mirroring the real client)
// ---------------------------------------------------------------------------

// Login performs the unchanged client's credential flow (§4.2):
//
//	GET  /sanctum/csrf-cookie      (jar seeds XSRF-TOKEN + session cookies)
//	POST /login                   {email,password}
//	POST /user/confirm-password   {password}
//	POST /tokens                  {"name": ...} → bearer token
//	GET  /api/me                  (bearer; identifies the account)
//	POST /logout                  (best-effort session cleanup)
//
// Each step's status is asserted baseline-pin vs contract-2xx. The issued
// token is registered as a secret before it can appear in evidence.
// Returns the bearer token for api-client calls.
func (s *Session) Login(role string) string {
	s.t.Helper()
	acct := s.Account(role)
	pw := s.Password(role)

	res := s.do(s.web, http.MethodGet, "/sanctum/csrf-cookie", "", nil, "", true)
	s.WantStatusClass(res, 204, "2xx")
	if res.Err != nil {
		s.t.Fatalf("cases %s: login %s: csrf-cookie transport error: %v", s.ID, role, res.Err)
	}

	res = s.do(s.web, http.MethodPost, "/login", "",
		mustJSON(s.t, map[string]string{"email": acct.Email, "password": pw}), "application/json", true)
	s.WantStatusClass(res, 200, "2xx")
	if res.Err != nil || res.Status < 200 || res.Status >= 300 {
		s.t.Fatalf("cases %s: login %s: POST /login status %d err %v", s.ID, role, res.Status, res.Err)
	}

	res = s.do(s.web, http.MethodPost, "/user/confirm-password", "",
		mustJSON(s.t, map[string]string{"password": pw}), "application/json", true)
	s.WantStatusClass(res, 201, "2xx")
	if res.Err != nil || res.Status < 200 || res.Status >= 300 {
		s.t.Fatalf("cases %s: login %s: confirm-password status %d err %v", s.ID, role, res.Status, res.Err)
	}

	res = s.do(s.web, http.MethodPost, "/tokens", "",
		mustJSON(s.t, map[string]string{"name": "wip conformance " + s.ID + " " + role}), "application/json", true)
	s.WantStatusClass(res, 201, "2xx")
	if res.Err != nil || res.Status < 200 || res.Status >= 300 {
		s.t.Fatalf("cases %s: login %s: POST /tokens status %d err %v", s.ID, role, res.Status, res.Err)
	}
	var issued struct {
		Token string `json:"token"`
	}
	s.DecodeJSON(res, &issued)
	if issued.Token == "" {
		s.t.Fatalf("cases %s: login %s: token issuance returned no token", s.ID, role)
	}
	// Register BEFORE any further exchange can echo it (§5.4).
	s.Secrets.Add(issued.Token, "<redacted:bearer>")

	me := s.JSON(http.MethodGet, "/api/me", issued.Token, nil)
	s.WantStatusClass(me, 200, "2xx")

	// Best-effort session logout — recorded, never asserted (mirrors the
	// client's deferred cleanup).
	s.do(s.web, http.MethodPost, "/logout", "", nil, "", true)

	return issued.Token
}

// mustJSON marshals a request body; failure is a harness bug.
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal request body: %v", err)
	}
	return raw
}

// ---------------------------------------------------------------------------
// J8: origin pairing (profile §11.6)
// ---------------------------------------------------------------------------

// Pair binds an installation_id to a repo through the public API:
//
//	GET  {repo}                 (read — any 2xx JSON per J8)
//	POST {repo}/origins         {"installation_id": ...}
//
// installationID is optional — omitted, a fresh UUID is generated
// (client-side identity, profile §11.6). The pairing is recorded so
// UploadChanges can build change envelopes.
func (s *Session) Pair(bearer, repoRef string, installationID ...string) {
	s.t.Helper()
	inst := ""
	if len(installationID) > 0 {
		inst = installationID[0]
	}
	if inst == "" {
		inst = NewInstallationID()
	}
	path, err := s.RepoPath(repoRef)
	if err != nil {
		s.t.Fatalf("cases %s: pair: %v", s.ID, err)
	}
	res := s.JSON(http.MethodGet, path, bearer, nil)
	s.WantStatusClass(res, 200, "2xx")
	res = s.JSON(http.MethodPost, path+"/origins", bearer,
		map[string]string{"installation_id": inst})
	s.WantStatusClass(res, 200, "2xx")
	s.pairings[repoRef] = inst
}

// InstallationID returns the recorded pairing for a repo ref.
func (s *Session) InstallationID(repoRef string) (string, bool) {
	id, ok := s.pairings[repoRef]
	return id, ok
}

// ---------------------------------------------------------------------------
// Exchange: changes upload/download (profile §4/§11)
// ---------------------------------------------------------------------------

// sourceEnvelope is the minimal probe of an ExperimentSource needed to
// build the upload envelope (§2.4 wire shape, PascalCase per Go marshaling).
type sourceEnvelope struct {
	Host    string `json:"Host"`
	Actions []struct {
		Event struct {
			ID          string `json:"ID"`
			Causation   string `json:"Causation"`
			Correlation string `json:"Correlation"`
			Repo        string `json:"Repo"`
		} `json:"Event"`
	} `json:"Actions"`
}

// UploadChanges POSTs one change envelope per source document to
// {repo}/changes. Each source must be a complete ExperimentSource whose
// Host equals the repo's paired installation_id; group_id is the first
// action's Event.ID, source_repo_id its Event.Repo. Status is NOT
// auto-asserted — upload cases assert 200/409/422 themselves.
func (s *Session) UploadChanges(bearer, repoRef string, sources ...[]byte) *runner.Result {
	s.t.Helper()
	inst, ok := s.pairings[repoRef]
	if !ok {
		s.t.Fatalf("cases %s: upload to %q: no recorded pairing — call Pair first", s.ID, repoRef)
	}
	path, err := s.RepoPath(repoRef)
	if err != nil {
		s.t.Fatalf("cases %s: upload: %v", s.ID, err)
	}
	changes := make([]map[string]any, 0, len(sources))
	for i, src := range sources {
		var env sourceEnvelope
		if err := json.Unmarshal(src, &env); err != nil {
			s.t.Fatalf("cases %s: upload source %d is not valid JSON: %v", s.ID, i, err)
		}
		if len(env.Actions) == 0 {
			s.t.Fatalf("cases %s: upload source %d has no actions", s.ID, i)
		}
		first := env.Actions[0].Event
		if env.Host != inst {
			s.t.Fatalf("cases %s: upload source %d Host %q != paired installation %q (fixture bug)", s.ID, i, env.Host, inst)
		}
		if first.ID == "" || first.Repo == "" || first.Correlation != first.ID || first.Causation != first.ID {
			s.t.Fatalf("cases %s: upload source %d is not an origin group (id=%q corr=%q caus=%q)", s.ID, i, first.ID, first.Correlation, first.Causation)
		}
		changes = append(changes, map[string]any{
			"version":         1,
			"installation_id": inst,
			"group_id":        first.ID,
			"source_repo_id":  first.Repo,
			"source":          string(src),
		})
	}
	return s.JSON(http.MethodPost, path+"/changes", bearer, map[string]any{"changes": changes})
}

// FeedChange is one row of the download feed (lowercase wire keys per
// ExchangeController::download).
type FeedChange struct {
	Version        int    `json:"version"`
	Sequence       int64  `json:"sequence"`
	InstallationID string `json:"installation_id"`
	GroupID        string `json:"group_id"`
	SourceRepoID   string `json:"source_repo_id"`
	Source         string `json:"source"`
	UploaderID     int64  `json:"uploader_id"`
	ReceivedAt     string `json:"received_at"`
}

// FeedPage is one download response: the requested cursor, the returned
// rows, and the server's next cursor.
type FeedPage struct {
	After   int64
	Changes []FeedChange
	Cursor  int64
	Result  *runner.Result
}

// Change returns row i of the page (panics out of range — a case bug).
func (p *FeedPage) Change(i int) FeedChange { return p.Changes[i] }

// DownloadChanges GETs {repo}/changes?after=N and parses the feed.
// Status is NOT auto-asserted — download cases assert themselves.
func (s *Session) DownloadChanges(bearer, repoRef string, after int64) *FeedPage {
	s.t.Helper()
	path, err := s.RepoPath(repoRef)
	if err != nil {
		s.t.Fatalf("cases %s: download: %v", s.ID, err)
	}
	res := s.JSON(http.MethodGet, fmt.Sprintf("%s/changes?after=%d", path, after), bearer, nil)
	page := &FeedPage{After: after, Result: res}
	if res.Err != nil {
		return page
	}
	var body struct {
		Changes []FeedChange `json:"changes"`
		Cursor  int64        `json:"cursor"`
	}
	if err := json.Unmarshal(res.Body, &body); err != nil {
		s.t.Fatalf("cases %s: decode changes feed: %v", s.ID, err)
	}
	page.Changes = body.Changes
	page.Cursor = body.Cursor
	return page
}

// AssertFeedContiguous verifies the §4 feed invariant on a download page:
// non-empty pages continue exactly after+1..after+N and the cursor equals
// the last sequence; an empty page's cursor equals `after`.
func (s *Session) AssertFeedContiguous(page *FeedPage) {
	s.t.Helper()
	if page == nil || page.Result == nil || page.Result.Step == 0 {
		s.t.Fatalf("cases %s: feed assert without a recorded step", s.ID)
	}
	step := page.Result.Step
	if len(page.Changes) == 0 {
		s.Assert(step, "feed", map[string]any{"cursor": page.After}, map[string]any{"cursor": page.Cursor},
			page.Cursor == page.After, fmt.Sprintf("empty page cursor %d != after %d", page.Cursor, page.After))
		return
	}
	want := page.After
	ok := true
	var detail strings.Builder
	for i, ch := range page.Changes {
		want++
		if ch.Sequence != want {
			ok = false
			fmt.Fprintf(&detail, " change[%d].sequence=%d want %d;", i, ch.Sequence, want)
		}
	}
	last := page.Changes[len(page.Changes)-1].Sequence
	if page.Cursor != last {
		ok = false
		fmt.Fprintf(&detail, " cursor=%d != last sequence %d;", page.Cursor, last)
	}
	s.Assert(step, "feed", map[string]any{"first": page.After + 1, "count": len(page.Changes), "cursor": last},
		map[string]any{"sequences": seqList(page.Changes), "cursor": page.Cursor}, ok,
		"feed contiguous"+detail.String())
}

func seqList(changes []FeedChange) []int64 {
	out := make([]int64, len(changes))
	for i, c := range changes {
		out[i] = c.Sequence
	}
	return out
}

// AssertSourceBytesEqual verifies a downloaded source string is
// byte-identical to the uploaded bytes (§5.3 fidelity, profile §6.7).
// The assertion attaches to the page's recorded step.
func (s *Session) AssertSourceBytesEqual(page *FeedPage, index int, want []byte) {
	s.t.Helper()
	if page == nil || page.Result == nil || page.Result.Step == 0 {
		s.t.Fatalf("cases %s: source-bytes assert without a recorded step", s.ID)
	}
	if index < 0 || index >= len(page.Changes) {
		s.t.Fatalf("cases %s: source-bytes assert index %d out of range (%d changes)", s.ID, index, len(page.Changes))
	}
	got := page.Changes[index].Source
	s.AssertSourceBytesOnStep(page.Result.Step, got, want)
}

// AssertSourceBytesOnStep is the step-explicit form for sources obtained
// outside a feed page (e.g. a blob GET body compared as string bytes is
// NOT this — blobs compare raw bodies via s.Assert/sha256).
func (s *Session) AssertSourceBytesOnStep(stepSeq int, got string, want []byte) {
	s.t.Helper()
	ok := bytes.Equal([]byte(got), want)
	s.Assert(stepSeq, "bytes",
		map[string]any{"sha256": runner.SHA256Hex(want), "bytes": len(want)},
		map[string]any{"sha256": runner.SHA256Hex([]byte(got)), "bytes": len(got)},
		ok, "source bytes equal")
}

// ---------------------------------------------------------------------------
// Admin mutations (§2.5)
// ---------------------------------------------------------------------------

// Mutate applies an admin-layer test-state change through the adapter —
// never the public API (§2.5).
func (s *Session) Mutate(op runner.Mutation) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := s.Adapter.Mutate(ctx, s.Target, s.Manifest, op); err != nil {
		s.t.Fatalf("cases %s: mutate %s: %v", s.ID, op.Kind, err)
	}
}
