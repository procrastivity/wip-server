package authlifecycle

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// webFlow is a local Session wrapper for the web-session surface
// (/sanctum/csrf-cookie, /login, /user/confirm-password, /tokens,
// /logout) that the frozen cases.Session API does not expose: s.do,
// s.web, s.jar and s.cr are private and only s.Login's fixed happy path
// is reachable. It mirrors the unchanged client's cookie-jar +
// X-XSRF-TOKEN echo behavior (client §0.1) and records exchanges into a
// parallel evidence case file (<case-id>.<tag>.json) inside the same
// run directory so §5.3 capture and §5.4 secret redaction still apply.
// Assertions on those steps use the same three-way baseline/contract
// verdict model as cases.expectStatus, recorded on the parallel case
// file; divergences are logged via t.Logf. Recorder.Finish merges
// unregistered case files from the run dir back into the rollup
// (runner.Recorder.mergeOrphanCaseFiles), so parallel results and
// divergence verdicts DO reach summary.json/divergences.json.
type webFlow struct {
	t     *testing.T
	s     *cases.Session
	rec   *runner.Recorder
	cr    *runner.CaseRecorder
	jar   http.CookieJar
	cl    *runner.Client
	worst string
	divs  []string
}

// newWebFlow builds a cookie-jar web client whose exchanges are
// recorded as evidence under the current run's cases/ directory. tag
// distinguishes parallel records within one case ("", "-b", ...).
func newWebFlow(t *testing.T, s *cases.Session, tag string) *webFlow {
	t.Helper()
	dir := webFlowEvidenceDir(t, s)
	rec, err := runner.NewRecorder(dir, s.Secrets)
	if err != nil {
		t.Fatalf("authlifecycle %s: web-flow recorder: %v", s.ID, err)
	}
	cr := rec.NewCase(runner.CaseMeta{
		ID:         s.ID + ".web" + tag,
		Category:   "authlifecycle",
		ProfileRef: s.ProfileRef,
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("authlifecycle %s: cookie jar: %v", s.ID, err)
	}
	w := &webFlow{t: t, s: s, rec: rec, cr: cr, jar: jar, worst: runner.ResultPass}
	w.cl = runner.NewRecordedClient(0, jar, cr, s.Secrets)
	return w
}

// finish seals the parallel case record. Call via defer right after
// newWebFlow.
func (w *webFlow) finish() {
	for _, d := range w.divs {
		w.t.Logf("authlifecycle %s: web-flow divergence: %s", w.s.ID, d)
	}
	w.cr.SetResult(w.worst, nil)
}

// webFlowEvidenceDir locates the active run's evidence directory by
// globbing contract/evidence/runs for the run-id suffix; falls back to
// a temp dir (evidence still recorded, just outside the run dir) when
// the layout is not found (e.g. --evidence-dir override).
func webFlowEvidenceDir(t *testing.T, s *cases.Session) string {
	t.Helper()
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
	dir, err := os.MkdirTemp("", "authlifecycle-webflow-")
	if err != nil {
		t.Fatalf("authlifecycle %s: web-flow evidence dir: %v", s.ID, err)
	}
	t.Logf("authlifecycle %s: run evidence dir not found; web-flow evidence under %s", s.ID, dir)
	return dir
}

// sanitizeName mirrors cases.sanitizeName (private there) for the
// evidence-dir glob; target names are already restricted to
// [a-zA-Z0-9-_] so this is normally identity.
func sanitizeName(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// xsrf reads the XSRF-TOKEN cookie from the jar and returns the decoded
// value for the X-XSRF-TOKEN echo header (client §0.1).
func (w *webFlow) xsrf() string {
	u, err := url.Parse(w.s.Target.Origin)
	if err != nil {
		return ""
	}
	for _, c := range w.jar.Cookies(u) {
		if c.Name == "XSRF-TOKEN" {
			if v, err := url.QueryUnescape(c.Value); err == nil {
				return v
			}
			return c.Value
		}
	}
	return ""
}

// request performs one recorded web-surface exchange. withXSRF controls
// the X-XSRF-TOKEN echo; body is JSON-marshaled when non-nil.
func (w *webFlow) request(method, path string, body any, withXSRF bool) *runner.Result {
	w.t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			w.t.Fatalf("authlifecycle %s: marshal %s %s: %v", w.s.ID, method, path, err)
		}
	}
	req, err := http.NewRequest(method, w.s.Target.Origin+path, nil)
	if err != nil {
		w.t.Fatalf("authlifecycle %s: build %s %s: %v", w.s.ID, method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withXSRF {
		if xsrf := w.xsrf(); xsrf != "" {
			req.Header.Set("X-XSRF-TOKEN", xsrf)
		}
	}
	return w.cl.Do(req, raw)
}

func (w *webFlow) get(path string) *runner.Result {
	return w.request(http.MethodGet, path, nil, true)
}

func (w *webFlow) post(path string, body any) *runner.Result {
	return w.request(http.MethodPost, path, body, true)
}

// csrfCookie GETs /sanctum/csrf-cookie — the REQUIRED session entry
// point (profile §3.3, J1 step 1).
func (w *webFlow) csrfCookie() *runner.Result {
	return w.get("/sanctum/csrf-cookie")
}

// login POSTs /login {email,password} (J1 step 2).
func (w *webFlow) login(email, password string) *runner.Result {
	return w.post("/login", map[string]any{"email": email, "password": password})
}

// confirmPassword POSTs /user/confirm-password (J1 step 4).
func (w *webFlow) confirmPassword(password string) *runner.Result {
	return w.post("/user/confirm-password", map[string]any{"password": password})
}

// issueToken POSTs /tokens {name} after confirmation (J1 step 5) and
// returns the issued bearer token (response {"token": ...}, profile
// §3.4). The token is denylist-redacted in evidence automatically.
func (w *webFlow) issueToken(name string) (string, *runner.Result) {
	res := w.post("/tokens", map[string]any{"name": name})
	if res == nil || res.Err != nil || res.Status < 200 || res.Status >= 300 {
		return "", res
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(res.Body, &body); err != nil || body.Token == "" {
		return "", res
	}
	return body.Token, res
}

// logout POSTs /logout (J1 step 3, deferred best-effort).
func (w *webFlow) logout() *runner.Result {
	return w.post("/logout", nil)
}

// decode unmarshals a successful response body; fatals on transport or
// JSON errors (mirrors s.DecodeJSON).
func (w *webFlow) decode(res *runner.Result, v any) {
	w.t.Helper()
	if res == nil || res.Err != nil {
		w.t.Fatalf("authlifecycle %s: web-flow transport error: %v", w.s.ID, res)
	}
	if err := json.Unmarshal(res.Body, v); err != nil {
		w.t.Fatalf("authlifecycle %s: web-flow decode: %v (body %.400s)", w.s.ID, err, res.Body)
	}
}

// ------------------------------------------------------------------
// Assertions on parallel (web-flow) steps — same three-way verdict
// model as cases.expectStatus/AssertContract, recorded on w.cr.
// ------------------------------------------------------------------

func (w *webFlow) track(verdict, detail string) {
	switch verdict {
	case runner.VerdictFail:
		w.worst = runner.ResultFail
	case runner.VerdictDivergence:
		if w.worst != runner.ResultFail {
			w.worst = runner.ResultDivergence
		}
		w.divs = append(w.divs, detail)
	}
}

// wantStatus asserts a status with the full baseline/contract
// three-way model. contractDesc is the human-readable contract
// envelope recorded in the assert's expect block.
func (w *webFlow) wantStatus(res *runner.Result, baseline int, contract cases.StatusMatcher, contractDesc, note string) {
	w.t.Helper()
	if res == nil || res.Step == 0 {
		w.t.Fatalf("authlifecycle %s: status assertion without a recorded step", w.s.ID)
	}
	observed := res.Status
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
	w.cr.AddAssert(res.Step, runner.Assert{
		Kind:     "status",
		Expect:   map[string]any{"baseline": baseline, "contract": contractDesc},
		Observed: observed,
		Verdict:  verdict,
		Detail:   detail,
	})
	w.track(verdict, detail)
}

// wantExact pins an exact baseline status and requires the same status
// contract-side.
func (w *webFlow) wantExact(res *runner.Result, code int, note string) {
	w.wantStatus(res, code, cases.ExactStatus(code), fmt.Sprintf("%d", code), note)
}

// want2xx pins a baseline status while allowing any 2xx contract-side.
func (w *webFlow) want2xx(res *runner.Result, baseline int, note string) {
	w.wantStatus(res, baseline, cases.StatusClass("2xx"), "2xx", note)
}

// want4xx pins a baseline status while allowing any 4xx contract-side
// (the "must reject" envelope for authz/authn failures).
func (w *webFlow) want4xx(res *runner.Result, baseline int, note string) {
	w.wantStatus(res, baseline, cases.StatusClass("4xx"), "4xx", note)
}

// wantIn pins a baseline status with an explicit contract code set.
func (w *webFlow) wantIn(res *runner.Result, baseline int, contractDesc string, codes []int, note string) {
	w.wantStatus(res, baseline, cases.StatusIn(codes...), contractDesc, note)
}

// assert records a pass/fail semantic assertion on a web-flow step.
func (w *webFlow) assert(step int, kind string, expect, observed any, ok bool, detail string) {
	w.t.Helper()
	verdict := runner.VerdictPass
	if !ok {
		verdict = runner.VerdictFail
	}
	w.cr.AddAssert(step, runner.Assert{
		Kind: kind, Expect: expect, Observed: observed, Verdict: verdict, Detail: detail,
	})
	w.track(verdict, detail)
}

// assertContract records a three-way semantic assertion on a web-flow
// step (mirrors cases.Session.AssertContract).
func (w *webFlow) assertContract(step int, kind string, expect, observed, contractObserved any, inContract bool, detail string) {
	w.t.Helper()
	verdict := runner.VerdictFail
	if assertEqual(expect, observed) {
		verdict = runner.VerdictPass
	} else if inContract {
		verdict = runner.VerdictDivergence
	}
	w.cr.AddAssert(step, runner.Assert{
		Kind: kind, Expect: expect, Observed: observed, Verdict: verdict, Detail: detail,
	})
	w.track(verdict, detail)
}

// assertEqual mirrors the cases package's equality used by
// AssertContract: fmt %v comparison of expect vs observed.
func assertEqual(a, b any) bool {
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}
