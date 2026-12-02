package authlifecycle

import (
	"net/http"
	"strings"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthUnauthenticated pins the unauthenticated/invalid-credential
// surface (profile §3.2, §4 J5, §9): every protected endpoint must
// reject with a client error — baseline 401 — and the session entry
// point must stay reachable.
func TestAuthUnauthenticated(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.unauthenticated.protected-401",
		Category:   "auth",
		ProfileRef: "public-profile.md §3.2 bearer-only, §4 J5 invalid/revoked token, §9 authz",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}},
			Repos:    []runner.RepoSpec{{Ref: "repo", Org: "owner"}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			orgPath, err := s.OrgPath("owner")
			if err != nil {
				t.Fatalf("org path: %v", err)
			}
			repoPath, err := s.RepoPath("repo")
			if err != nil {
				t.Fatalf("repo path: %v", err)
			}
			inst := cases.NewInstallationID()
			digest := strings.Repeat("a", 64)

			// Positive control: the session entry point is reachable
			// without credentials and sets the XSRF-TOKEN cookie the
			// client echoes (profile §3.3).
			res := s.JSON(http.MethodGet, "/sanctum/csrf-cookie", "", nil)
			s.WantStatusClass(res, 204, "2xx")
			names := setCookieNames(res.Header.Values("Set-Cookie"))
			xsrfSet := hasCookieName(names, "XSRF-TOKEN")
			s.AssertContract(res.Step, "header", true, xsrfSet,
				map[string]any{"xsrf_token_cookie": xsrfSet, "cookies": names},
				true,
				"XSRF-TOKEN cookie set (§3.3 Sanctum scheme; absence also legal if server omits CSRF per §11.8)")

			unauth := []struct {
				method, path string
				body         any
			}{
				{http.MethodGet, "/api/me", nil},
				{http.MethodGet, "/api/organizations", nil},
				{http.MethodGet, orgPath, nil},
				{http.MethodGet, orgPath + "/repos", nil},
				{http.MethodPost, orgPath + "/repos", map[string]any{"name": "x", "slug": "x-" + cases.NewULID()[:8], "creation_key": cases.NewUUID()}},
				{http.MethodGet, repoPath, nil},
				{http.MethodGet, repoPath + "/deletion", nil},
				{http.MethodGet, repoPath + "/changes?after=0", nil},
				{http.MethodDelete, repoPath, nil},
				{http.MethodPost, repoPath + "/origins", map[string]any{"installation_id": inst}},
				{http.MethodPost, repoPath + "/changes", map[string]any{"changes": []any{map[string]any{
					"version": 1, "installation_id": inst, "group_id": cases.NewULID(),
					"source_repo_id": cases.NewULID(), "source": "{}",
				}}}},
				{http.MethodGet, repoPath + "/blobs/" + digest, nil},
				{http.MethodDelete, "/api/token", nil},
			}
			for _, p := range unauth {
				res := s.JSON(p.method, p.path, "", p.body)
				s.ExpectStatus(res, 401, cases.StatusClass("4xx"),
					"unauthenticated request rejected (baseline 401, contract 4xx)")
			}
			// Blob PUT unauthenticated (raw body path).
			res = s.Raw(http.MethodPut, repoPath+"/blobs/"+digest+"?length=1", "", []byte("x"), "application/octet-stream")
			s.ExpectStatus(res, 401, cases.StatusClass("4xx"),
				"unauthenticated blob PUT rejected (baseline 401)")

			// Web-session route without any session/CSRF material:
			// the CSRF gate fires before auth → 419 (baseline), still
			// a client-error rejection.
			res = s.JSON(http.MethodPost, "/tokens", "", map[string]any{"name": "x"})
			s.ExpectStatus(res, 419, cases.StatusClass("4xx"),
				"unauthenticated /tokens → 419 CSRF gate before auth (baseline 419)")

			// Malformed / unknown bearer tokens are equally rejected.
			for _, bearer := range []string{
				"not-a-token",
				"999999|definitely-not-a-real-secret-value-0123456789",
				"|",
			} {
				res := s.JSON(http.MethodGet, "/api/me", bearer, nil)
				s.ExpectStatus(res, 401, cases.StatusClass("4xx"),
					"invalid bearer rejected (baseline 401)")
			}
		},
	})
}
