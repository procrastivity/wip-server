// Package clientjourneys drives the UNCHANGED, compiled wip client
// binary as a subprocess through real password/manual-pair journeys
// against the disposable target (step-07 of the wip-server-contract
// matter; contract/inventory/wip-client-journeys.md, profile §3–§5).
//
// What this package proves that the in-process Session cannot:
//
//   - no hand-edited credential registry and no shared cloned client
//     store: every Client gets isolated HOME/XDG_CONFIG_HOME/
//     XDG_DATA_HOME under a per-case temp dir; credentials.json and
//     wip.db are written only by the client itself, and we only READ
//     them for assertions;
//   - retained identities survive reopen: each `wip plumbing sync`
//     invocation is a fresh process re-reading credentials.json — the
//     wire log proves /api/me + discovery succeed with zero auth
//     endpoints after the first login;
//   - creation-response loss is reproducible: the fault proxy drops the
//     POST /repos response after the upstream commit, exactly once, and
//     the client's pending-creation record + idempotent replay recover
//     it — verified server-side through the Session API.
//
// Operator credentials and ordinary checkouts are never touched: the
// subprocess env is scrubbed of WIP_*/XDG_*/GIT_*/proxy variables and
// all cwd's live under the harness temp dir.
//
// Run:
//
//	cd contract/fixtures
//	WIP_CONFORMANCE_TARGET=cloud-baseline \
//	  /tmp/wip-exchange-env.sh go test -count=1 ./internal/clientjourneys/ -v
package clientjourneys

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

func TestMain(m *testing.M) {
	code := cases.Main(m)
	cleanupClientBuild()
	os.Exit(code)
}

// ---------------------------------------------------------------------------
// Shared journey helpers
// ---------------------------------------------------------------------------

// wirePath strips the query string from a recorded call path.
func wirePath(c wireCall) string {
	p, _, _ := strings.Cut(c.Path, "?")
	return p
}

// wireCalls returns the subset of calls whose method and path (query
// stripped) match exactly.
func wireCalls(calls []wireCall, method, path string) []wireCall {
	var out []wireCall
	for _, c := range calls {
		if c.Method == method && wirePath(c) == path {
			out = append(out, c)
		}
	}
	return out
}

// wireCallsPrefix returns calls whose path starts with prefix.
func wireCallsPrefix(calls []wireCall, method, prefix string) []wireCall {
	var out []wireCall
	for _, c := range calls {
		if c.Method == method && strings.HasPrefix(wirePath(c), prefix) {
			out = append(out, c)
		}
	}
	return out
}

// authFlowPaths are the J1 login-journey endpoints (profile §3.3). A
// retained-identity assertion fails if any appear after the first login.
var authFlowPaths = map[string]bool{
	"/sanctum/csrf-cookie":   true,
	"/login":                 true,
	"/logout":                true,
	"/user/confirm-password": true,
	"/tokens":                true,
}

// authFlowCalls filters a wire log down to J1 auth-endpoint calls.
func authFlowCalls(calls []wireCall) []wireCall {
	var out []wireCall
	for _, c := range calls {
		if authFlowPaths[wirePath(c)] {
			out = append(out, c)
		}
	}
	return out
}

// loginClient performs the real J1 login through the unchanged client:
// `wip plumbing sync login --server <proxy> --email <> --password-file <>`.
// Asserts the pinned wire statuses and that the client itself wrote a
// private credential registry; registers the issued token as a secret.
// Returns the client-held bearer token ("" when the registry parse
// failed — the case's own asserts already recorded the failure).
func loginClient(h *Harness, c *Client, email, password string, userID int64) string {
	h.t.Helper()
	pwFile := c.PasswordFile(password)
	res := c.Run("plumbing", "sync", "login",
		"--server", h.ServerOrigin(),
		"--email", email,
		"--password-file", pwFile)
	h.wantExit(res, 0, "wip plumbing sync login via --password-file (J1, no prompt, no registry edit)")

	// Wire shape of the J1 flow (profile §3.3, client §4): csrf-cookie →
	// /login → confirm-password → /tokens → /api/me → session /logout.
	csrf := wireCalls(res.Wire, "GET", "/sanctum/csrf-cookie")
	if len(csrf) == 1 {
		h.wantExact(csrf[0], 204, "J1 step 1: csrf-cookie (baseline 204)")
	}
	login := wireCalls(res.Wire, "POST", "/login")
	if len(login) == 1 {
		h.wantExact(login[0], 200, "J1 step 2: password login (baseline 200)")
	}
	confirm := wireCalls(res.Wire, "POST", "/user/confirm-password")
	if len(confirm) == 1 {
		h.wantExact(confirm[0], 201, "J1 step 4: confirm-password gate (baseline 201)")
	}
	tokens := wireCalls(res.Wire, "POST", "/tokens")
	if len(tokens) == 1 {
		h.wantExact(tokens[0], 201, "J1 step 5: token issuance (baseline 201)")
	}
	me := wireCalls(res.Wire, "GET", "/api/me")
	if len(me) == 1 {
		h.wantExact(me[0], 200, "J1 step 6: account identify /api/me (baseline 200)")
	}
	h.assert(res.Step, "login-wire", "J1 sequence present",
		fmt.Sprintf("%d proxied calls", len(res.Wire)), len(res.Wire) >= 5,
		"login journey exercised the real wire sequence through the proxy")

	// The credential registry was written BY THE CLIENT — never by us.
	// Parse it read-only, verify shape/privacy, register the token.
	creds := c.ReadCredentials(h.t)
	conn, ok := creds["default"]
	h.assert(res.Step, "credential-registry",
		map[string]any{"server": h.ServerOrigin(), "account": fmt.Sprint(userID), "token": "nonempty"},
		map[string]any{"server": conn.Server, "account": conn.Account, "token_set": conn.Token != ""},
		ok && conn.Server == h.ServerOrigin() && conn.Account == fmt.Sprint(userID) && conn.Token != "",
		"client wrote its own OS-private credential registry (no hand edit, no shared store)")
	if conn.Token != "" {
		h.Secrets().Add(conn.Token, "<redacted:bearer>")
	}
	h.assert(res.Step, "credential-privacy",
		"0600 file / 0700 dir",
		fmt.Sprintf("file=%04o dir=%04o", fileMode(h.t, c.CredentialPath()), fileMode(h.t, c.SyncDir())),
		fileMode(h.t, c.CredentialPath())&0o077 == 0 && fileMode(h.t, c.SyncDir())&0o077 == 0,
		"credential registry and sync dir are owner-private")

	// NB: the cloned store (wip.db) is created by `wip init`, not login —
	// cases assert it after their first init.
	return conn.Token
}

// assertClientStore verifies the client's cloned store exists and lives
// under its isolated XDG_DATA_HOME — call after the first `wip init`.
func assertClientStore(h *Harness, c *Client, step int) {
	h.t.Helper()
	db := c.StoreDB(h.t)
	h.assert(step, "client-store",
		"nonempty path under client data home",
		db,
		db != "" && strings.HasPrefix(db, c.DataHome()),
		"cloned client store (wip.db) lives under the isolated XDG_DATA_HOME")
}

// assertNoAuthEndpoints asserts a wire log contains zero J1 auth calls —
// the retained-identity proof (fresh process, token reused, no re-login).
func assertNoAuthEndpoints(h *Harness, res *ExecResult, note string) {
	h.t.Helper()
	auth := authFlowCalls(res.Wire)
	paths := make([]string, 0, len(auth))
	for _, c := range auth {
		paths = append(paths, c.Method+" "+c.Path)
	}
	h.assert(res.Step, "retained-identity", []string{}, paths, len(auth) == 0,
		"fresh client process reused the retained token; no login endpoints re-hit — "+note)
}

// ---------------------------------------------------------------------------
// Case 1: real login → retained identity across reopen → pair → run →
// logout → revocation. (journey inventory J1–J8 subset; two-client sync
// is step-08.)
// ---------------------------------------------------------------------------

func TestClientLoginPairRun(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "clientjourneys.login.pair-run",
		Category:   "clientjourneys",
		ProfileRef: "public-profile.md §3 auth/J1, §4 J8 pairing, §5.1 origins, §11.6; client §1,§4,§5,§6; inventory J1–J8",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}},
			Repos:    []runner.RepoSpec{{Ref: "target", Org: "owner", Slug: "conf-cj-pair-target"}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			h := newHarness(t, s, "")
			defer h.finish()

			acct := s.Account("owner")
			orgID := acct.PersonalOrgID
			repoID := s.Manifest.Repos["target"].ID
			if repoID == "" {
				t.Fatalf("clientjourneys %s: adapter repo has no ID", s.ID)
			}
			repoPath, err := s.RepoPath("target")
			if err != nil {
				t.Fatalf("clientjourneys %s: repo path: %v", s.ID, err)
			}

			c := h.NewClient("owner")
			clone := c.Mkdir("clone")
			c.GitClone(clone, "https://git.example.test/team/app.git")

			// ---- J3/J9a: `wip init` — local attach only. Default config has
			// onboarding.on_init=false, so zero network I/O is expected.
			res := c.RunIn(clone, "init")
			h.clientRevisionAssert(res.Step)
			h.wantExit(res, 0, "wip init attaches clone+worktree; onboarding disabled by default config")
			h.assert(res.Step, "wire", 0, len(res.Wire), len(res.Wire) == 0,
				"init performed zero network I/O — no shared/remote state touched")
			assertClientStore(h, c, res.Step)
			h.assert(res.Step, "isolation",
				"client roots under harness tempdir",
				[]string{c.ConfigHome(), c.DataHome()},
				strings.HasPrefix(c.ConfigHome(), h.tempDir) && strings.HasPrefix(c.DataHome(), h.tempDir),
				"XDG_CONFIG_HOME/XDG_DATA_HOME confined to the per-case sandbox")

			// ---- J1: real password login (non-interactive --password-file).
			clientToken := loginClient(h, c, acct.Email, s.Password("owner"), acct.UserID)

			// The client-held token is valid server-side before logout.
			if clientToken != "" {
				meRes := s.JSON("GET", "/api/me", clientToken, nil)
				s.WantStatusClass(meRes, 200, "2xx")
			}

			// ---- Retained identity across reopen: `sync repos` runs in a
			// NEW process; it must authenticate with the saved token only.
			res = c.Run("plumbing", "sync", "repos")
			h.wantExit(res, 0, "sync repos in a fresh process with retained credentials")
			assertNoAuthEndpoints(h, res, "sync repos")
			h.assert(res.Step, "repos-list",
				[]string{orgID, repoID},
				[]string{present(res.Stdout, orgID), present(res.Stdout, repoID)},
				strings.Contains(res.Stdout, orgID) && strings.Contains(res.Stdout, repoID),
				"sync repos output names the provisioned org and repo")
			for _, call := range res.Wire {
				if call.Method == "GET" {
					h.want2xx(call, 200, "discovery GET "+wirePath(call))
				}
			}

			// ---- J8: explicit pair of the local clone to the server repo.
			res = c.RunIn(clone, "plumbing", "sync", "pair", "--org", orgID, "--server-repo", repoID)
			h.wantExit(res, 0, "sync pair binds the clone to the server repo")
			meCalls := wireCalls(res.Wire, "GET", "/api/me")
			if len(meCalls) == 1 {
				h.wantExact(meCalls[0], 200, "pair: account identify")
			}
			repoGet := wireCalls(res.Wire, "GET", repoPath)
			if len(repoGet) == 1 {
				h.wantExact(repoGet[0], 200, "pair: GET destination repo (J8)")
			}
			originPosts := wireCalls(res.Wire, "POST", repoPath+"/origins")
			if len(originPosts) == 1 {
				h.wantExact(originPosts[0], 200, "pair: POST /origins idempotent bind (baseline 200)")
			}
			h.assert(res.Step, "pair-wire",
				"GET repo + POST origins",
				len(res.Wire),
				len(repoGet) == 1 && len(originPosts) == 1,
				"pair performed the J8 wire sequence")

			// ---- J10a: one explicit exchange pass.
			res = c.RunIn(clone, "plumbing", "sync", "run")
			h.wantExit(res, 0, "sync run: one explicit exchange pass")
			originPosts = wireCalls(res.Wire, "POST", repoPath+"/origins")
			if len(originPosts) >= 1 {
				h.wantExact(originPosts[0], 200, "run: idempotent POST /origins re-register")
			}
			changesGet := wireCallsPrefix(res.Wire, "GET", repoPath+"/changes")
			if len(changesGet) >= 1 {
				h.wantExact(changesGet[0], 200, "run: GET /changes feed pass (baseline 200)")
			}
			h.assert(res.Step, "run-wire",
				"exchange pass calls present",
				len(res.Wire),
				len(originPosts) >= 1 && len(changesGet) >= 1,
				"run performed origins re-register + feed pass")

			// ---- Offline binding inventory: no network at all.
			res = c.Run("plumbing", "sync", "bindings")
			h.wantExit(res, 0, "sync bindings lists retained bindings offline")
			h.assert(res.Step, "wire", 0, len(res.Wire), len(res.Wire) == 0,
				"bindings is offline — zero network I/O")
			h.assert(res.Step, "binding-endpoint",
				repoPath,
				"present", strings.Contains(res.Stdout, repoPath),
				"bindings output names the retained endpoint")

			// ---- Server-side verification through the Session API
			// (recorded in the main case file): the repo the client paired
			// is real, and its feed is contract-consistent.
			token := s.Login("owner")
			vres := s.JSON("GET", repoPath, token, nil)
			s.WantStatusClass(vres, 200, "2xx")
			page := s.DownloadChanges(token, "target", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)

			// ---- J6/J7: logout revokes exactly the saved token.
			res = c.Run("plumbing", "sync", "logout")
			h.wantExit(res, 0, "sync logout revokes the saved token")
			del := wireCalls(res.Wire, "DELETE", "/api/token")
			if len(del) == 1 {
				h.wantExact(del[0], 204, "logout: DELETE /api/token self-revocation (baseline 204)")
			}

			// ---- Post-logout: access is refused BEFORE any HTTP — the
			// credential registry entry now has an empty token.
			res = c.Run("plumbing", "sync", "repos")
			h.wantExitNonZero(res, "post-logout discovery must fail")
			h.assert(res.Step, "wire", 0, len(res.Wire), len(res.Wire) == 0,
				"no usable credential → refusal before any network I/O")
			h.assert(res.Step, "logout-refusal",
				"login required",
				res.Stdout+res.Stderr,
				strings.Contains(res.Stdout+res.Stderr, "login required"),
				"client reports credentials required after logout")

			// And the CLIENT's token really is dead server-side (the
			// Session's own token is a different credential — untouched).
			if clientToken != "" {
				dead := s.JSON("GET", "/api/me", clientToken, nil)
				s.WantStatusClass(dead, 401, "4xx")
			}
			live := s.JSON("GET", "/api/me", token, nil)
			s.WantStatusClass(live, 200, "2xx")
		},
	})
}

// present reports whether needle occurs in haystack (kept as a value so
// assert observed blocks read as booleans).
func present(haystack, needle string) string {
	if strings.Contains(haystack, needle) {
		return "present"
	}
	return "absent"
}

// ---------------------------------------------------------------------------
// Case 2: creation-response loss — the proxy drops the POST /repos
// response AFTER the upstream commit; the client's retained pending
// record + idempotent creation_key replay must recover exactly one repo.
// (profile §5.1/§5.3 J12, client §7, journey inventory J9 create path.)
// ---------------------------------------------------------------------------

var createRepoPath = regexp.MustCompile(`^/api/organizations/[^/]+/repos$`)

func TestClientCreateRepoLostResponse(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "clientjourneys.create.lost-response",
		Category:   "clientjourneys",
		ProfileRef: "public-profile.md §5.1 idempotent create/creation_key replay, §5.3 J12 lost response; client §7 pending creation; inventory J9/J12",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			h := newHarness(t, s, "")
			defer h.finish()

			acct := s.Account("owner")
			orgID := acct.PersonalOrgID
			origin := h.ServerOrigin()
			slug := "conf-created-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

			c := h.NewClient("owner")
			clone := c.Mkdir("clone")
			c.GitClone(clone, "https://git.example.test/team/created.git")

			// Onboarding-enabled config: the sync block REPLACES the shipped
			// default wholesale (config.Load merges per top-level key), so
			// connections/routes/onboarding are all spelled out. The route
			// sends every remote to the "default" connection; join mode ask
			// keeps the interactive prompts deterministic.
			c.WriteConfig("sync:\n" +
				"  connections:\n" +
				"    default:\n" +
				"      server: " + origin + "\n" +
				"  routes:\n" +
				"    - repo: \"**\"\n" +
				"      connection: default\n" +
				"  onboarding:\n" +
				"    on_init: true\n" +
				"    default_join: ask\n")

			// Login first: pending creation pins the account, and discovery
			// inside init needs the retained token.
			loginClient(h, c, acct.Email, s.Password("owner"), acct.UserID) // token unused here — Session API verifies instead

			// Arm the deterministic fault: the FIRST POST .../repos
			// response is dropped after the upstream commit lands.
			h.Proxy().DropResponse("create-repo-response-loss",
				func(method, path string) bool {
					return method == "POST" && createRepoPath.MatchString(path)
				}, 1)

			// ---- init #1 (PTY): onboarding → "Create a shared project" →
			// org → name → slug → "Create and pair". The POST response is
			// dropped, so the client must report an unknown outcome and
			// retain the pending record — never silently retry-create.
			res := c.RunInteractive(clone,
				[]string{"3", "1", "Conformance Created Repo", slug, "1"},
				"init")
			h.clientRevisionAssert(res.Step)
			assertClientStore(h, c, res.Step)
			h.wantExitNonZero(res, "dropped creation response must surface as a failure, not silent success")
			h.assert(res.Step, "lost-response-surfaced",
				"outcome may be unknown",
				res.Transcript,
				strings.Contains(string(res.Transcript), "outcome may be unknown"),
				"client reported the ambiguous creation outcome (no silent duplicate)")

			// The pending creation record is the client's recovery state.
			pendings := c.PendingCreationFiles(h.t)
			h.assert(res.Step, "pending-record", 1, len(pendings), len(pendings) == 1,
				"exactly one pending creation record retained after response loss")
			var pendingKey string
			if len(pendings) == 1 {
				pending := c.ReadPendingCreation(h.t, pendings[0])
				payload, _ := pending["Payload"].(map[string]any)
				key, _ := payload["creation_key"].(string)
				pendingKey = key
				h.assert(res.Step, "pending-payload",
					map[string]any{"slug": slug, "key": "uuid", "server": origin},
					map[string]any{"slug": payload["slug"], "key": key, "server": pending["Server"]},
					payload["slug"] == slug && pending["Server"] == origin && key != "",
					"pending record retains the exact creation payload + key + origin")
			}

			// Server-side truth: the repo DOES exist — the response was
			// lost after commit (profile §5.3 J12).
			token := s.Login("owner")
			repoID := serverRepoBySlug(t, s, token, orgID, slug)
			h.assert(res.Step, "server-committed",
				"repo exists server-side",
				repoID,
				repoID != "",
				"upstream committed the create despite the dropped response")

			// The dropped exchange itself is evidence: upstream returned
			// 201 and the proxy marked it.
			createCalls := wireCallsPrefix(res.Wire, "POST", "/api/organizations/")
			var dropped *wireCall
			for i := range createCalls {
				if createRepoPath.MatchString(wirePath(createCalls[i])) {
					dropped = &createCalls[i]
				}
			}
			if dropped != nil {
				h.wantExact(*dropped, 201, "dropped POST /repos: upstream committed 201 (baseline pin)")
				h.assert(dropped.Seq, "fault", true, dropped.Dropped, dropped.Dropped,
					"proxy dropped this response after upstream commit")
			}

			// ---- init #2 (PTY): the client must offer to resume the SAME
			// creation request — identical payload + creation_key.
			res = c.RunInteractive(clone, []string{"1", "0"}, "init")
			h.wantExit(res, 0, "second init resumes the pending creation and pairs")
			h.assert(res.Step, "resume-prompt",
				"Resume the same creation request",
				res.Transcript,
				strings.Contains(string(res.Transcript), "Resume the same creation request"),
				"client offered replay of the retained request, not a fresh create")

			// Pending record is consumed after successful pair.
			h.assert(res.Step, "pending-cleared", 0, len(c.PendingCreationFiles(h.t)),
				len(c.PendingCreationFiles(h.t)) == 0,
				"pending creation record removed after confirmed pair")

			// Exactly ONE repo with the slug — the replay did not duplicate.
			repoID2 := serverRepoBySlug(t, s, token, orgID, slug)
			h.assert(res.Step, "no-duplicate",
				map[string]any{"count": 1, "same_id": repoID},
				map[string]any{"id": repoID2},
				repoID2 != "" && repoID2 == repoID,
				"idempotent replay returned the same repo — no duplicate created")

			// Wire-level proof of the replay contract: two POST /repos,
			// byte-identical request bodies (same creation_key), first
			// dropped/201, second delivered/200.
			var posts []wireCall
			for _, call := range h.Proxy().Calls() {
				if call.Method == "POST" && createRepoPath.MatchString(wirePath(call)) {
					posts = append(posts, call)
				}
			}
			h.assert(res.Step, "replay-count", 2, len(posts), len(posts) == 2,
				"exactly two POST /repos attempts across both inits")
			if len(posts) == 2 {
				h.assert(res.Step, "replay-identical",
					"byte-identical request bodies",
					fmt.Sprintf("len %d vs %d", len(posts[0].ReqBody), len(posts[1].ReqBody)),
					string(posts[0].ReqBody) == string(posts[1].ReqBody),
					"replay resent the identical payload incl. creation_key")
				h.assert(res.Step, "replay-key", pendingKey, extractKey(posts[1].ReqBody),
					extractKey(posts[1].ReqBody) == pendingKey && pendingKey != "",
					"second attempt carried the retained creation_key")
				h.wantExact(posts[0], 201, "first POST /repos: upstream 201 (dropped)")
				h.wantExact(posts[1], 200, "replay POST /repos: baseline returns existing repo 200")
			}

			// ---- The created repo is now paired: an explicit run works.
			res = c.RunIn(clone, "plumbing", "sync", "run")
			h.wantExit(res, 0, "sync run against the recovered pairing")

			// Server-side feed sanity on the created repo (API-created repos
			// have no manifest ref, so address the path directly).
			createdPath := "/api/organizations/" + orgID + "/repos/" + repoID2
			vres := s.JSON("GET", createdPath, token, nil)
			s.WantStatusClass(vres, 200, "2xx")
			feed := serverRepoFeed(t, s, token, createdPath)
			s.WantStatusClass(feed.Result, 200, "2xx")
			s.AssertFeedContiguous(feed)
		},
	})
}

// serverRepoBySlug lists the org's repos via the Session API and returns
// the id of the repo carrying slug ("" when absent). Every call is
// recorded in the MAIN case evidence.
func serverRepoBySlug(t *testing.T, s *cases.Session, token, orgID, slug string) string {
	t.Helper()
	res := s.JSON("GET", "/api/organizations/"+orgID+"/repos?page=1", token, nil)
	s.WantStatusClass(res, 200, "2xx")
	var page struct {
		Data []struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body, &page); err != nil {
		t.Fatalf("clientjourneys %s: decode repo list: %v", s.ID, err)
	}
	for _, r := range page.Data {
		if r.Slug == slug {
			return r.ID
		}
	}
	return ""
}

// extractKey pulls creation_key out of a POST /repos request body.
func extractKey(body []byte) string {
	var payload struct {
		Key string `json:"creation_key"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return payload.Key
}

// serverRepoFeed downloads the change feed for an explicitly-addressed
// repo path (API-created repos have no manifest ref).
func serverRepoFeed(t *testing.T, s *cases.Session, token, repoPath string) *cases.FeedPage {
	t.Helper()
	res := s.JSON("GET", repoPath+"/changes?after=0", token, nil)
	page := &cases.FeedPage{After: 0, Result: res}
	var body struct {
		Changes []cases.FeedChange `json:"changes"`
		Cursor  int64              `json:"cursor"`
	}
	if err := json.Unmarshal(res.Body, &body); err == nil {
		page.Changes = body.Changes
		page.Cursor = body.Cursor
	}
	return page
}
