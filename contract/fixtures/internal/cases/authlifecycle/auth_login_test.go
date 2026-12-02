package authlifecycle

import (
	"net/http"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
)

// TestAuthLoginJourney covers the J1 login journey end-to-end
// (profile §3.3–§3.4, §4 J1): CSRF cookie + XSRF echo, the
// confirm-password gate before /tokens, token issuance shape, /api/me
// identity fields, and logout/session invalidation — plus the frozen
// s.Login happy path as official evidence.
func TestAuthLoginJourney(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.login.journey",
		Category:   "auth",
		ProfileRef: "public-profile.md §3.3 session/J1, §3.4 token issuance, §4 J1",
		Scenario:   cases.SingleAccount{Role: "owner"},
		Run: func(t *testing.T, s *cases.Session) {
			acct := s.Account("owner")
			email := acct.Email
			pw := s.Password("owner")

			wf := newWebFlow(t, s, "")
			defer wf.finish()

			// Step 1: CSRF cookie — REQUIRED entry point; sets XSRF-TOKEN.
			res := wf.csrfCookie()
			wf.want2xx(res, 204, "csrf-cookie any-2xx (baseline 204, §3.3)")
			names := setCookieNames(res.Header.Values("Set-Cookie"))
			xsrfSet := hasCookieName(names, "XSRF-TOKEN")
			wf.assertContract(res.Step, "header", true, xsrfSet,
				map[string]any{"xsrf_token_cookie": xsrfSet, "cookies": names},
				true,
				"XSRF-TOKEN cookie set (§3.3 Sanctum scheme; absent also legal if server omits CSRF, §11.8)")

			// Step 2: wrong password → non-2xx (baseline 422).
			res = wf.login(email, "wrong-"+pw)
			wf.want4xx(res, 422, "wrong password rejected (baseline 422)")

			// Step 2b: good login → 2xx (baseline 200).
			res = wf.login(email, pw)
			wf.want2xx(res, 200, "login success (baseline 200)")

			// Step 5 gate: /tokens BEFORE confirm-password → baseline 423.
			// Contract: enforcement optional (§4 J1) — a server MAY skip it,
			// but if it enforces, non-2xx MUST result.
			res = wf.post("/tokens", map[string]any{"name": "gate-probe"})
			wf.wantIn(res, 423, "{2xx-unenforced | 4xx-enforced}",
				[]int{200, 201, 202, 204, 400, 401, 403, 404, 409, 419, 422, 423, 429},
				"confirm-password gate (baseline 423; server MAY skip enforcement)")

			// Step 4: confirm-password wrong → non-2xx; right → 2xx.
			res = wf.confirmPassword("wrong-" + pw)
			wf.want4xx(res, 422, "confirm-password wrong password (baseline 422)")
			res = wf.confirmPassword(pw)
			wf.want2xx(res, 201, "confirm-password success (baseline 201)")

			// Step 5: /tokens → 201 + nonempty token (§3.4).
			token, tres := wf.issueToken("wip conformance webflow")
			wf.want2xx(tres, 201, "token issuance after confirm (baseline 201)")
			wf.assert(tres.Step, "json", "token nonempty", token != "",
				token != "", "issued bearer token nonempty (§3.4)")

			// /api/me with the web-issued token: numeric id == UserID.
			meRes := s.JSON(http.MethodGet, "/api/me", token, nil)
			s.WantStatusClass(meRes, 200, "2xx")
			var me map[string]any
			s.DecodeJSON(meRes, &me)
			idNum, idIsNum := me["id"].(float64)
			s.Assert(meRes.Step, "json",
				map[string]any{"id": acct.UserID, "id_type": "number"},
				map[string]any{"id": me["id"], "id_type": fmtTypeof(me["id"])},
				idIsNum && int64(idNum) == acct.UserID,
				"/api/me id is a JSON number equal to the provisioned user id (§11.10)")

			// Logout: outcome incidental (§4 J1 best-effort) — recorded only.
			wf.logout()

			// Post-logout: the session is dead → session-surface calls 401.
			res = wf.post("/tokens", map[string]any{"name": "post-logout"})
			wf.want4xx(res, 401, "session invalidated by logout (baseline 401)")
			res = wf.confirmPassword(pw)
			wf.want4xx(res, 401, "confirm-password after logout (baseline 401)")

			// The issued PAT is INDEPENDENT of the web session: it still
			// authenticates after logout (client relies on DELETE
			// /api/token for revocation, §2).
			meRes = s.JSON(http.MethodGet, "/api/me", token, nil)
			s.WantStatusClass(meRes, 200, "2xx")

			// Canonical happy path through the frozen Session helper —
			// official evidence for the full J1 sequence.
			token2 := s.Login("owner")
			meRes = s.JSON(http.MethodGet, "/api/me", token2, nil)
			s.WantStatusClass(meRes, 200, "2xx")
			s.DecodeJSON(meRes, &me)
			idNum, _ = me["id"].(float64)
			s.Assert(meRes.Step, "json",
				map[string]any{"id": acct.UserID},
				map[string]any{"id": me["id"]},
				int64(idNum) == acct.UserID,
				"second login yields same account identity (§2 stable id)")
		},
	})
}

func fmtTypeof(v any) string {
	switch v.(type) {
	case float64:
		return "number"
	case string:
		return "string"
	case nil:
		return "null"
	default:
		return "other"
	}
}
