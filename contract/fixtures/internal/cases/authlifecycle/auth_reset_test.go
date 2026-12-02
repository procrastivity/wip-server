package authlifecycle

import (
	"net/http"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthCredentialReset covers admin-channel password reset and the
// recovery journey (profile §2 operator recovery, §11.4): after
// MutateResetPassword the old password stops working, the new password
// logs in and yields a token for the SAME identity, and the survival
// of pre-reset bearer tokens / web sessions is pinned per baseline
// (the baseline admin mutation is hash-only; profile §2's stronger
// session/token revocation attaches to wip-server's account
// reset-password command — divergences here are expected review
// points, not fixture bugs).
func TestAuthCredentialReset(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.credentials.reset",
		Category:   "auth",
		ProfileRef: "public-profile.md §2 operator recovery/identity, §11.4 non-idempotent token issuance",
		Scenario:   cases.SingleAccount{Role: "owner"},
		Run: func(t *testing.T, s *cases.Session) {
			acct := s.Account("owner")
			email := acct.Email
			oldPW := s.Password("owner")

			// Live web session established BEFORE the reset (proves
			// whether sessions survive a hash-only credential reset).
			wf := newWebFlow(t, s, "")
			defer wf.finish()
			wf.csrfCookie()
			res := wf.login(email, oldPW)
			wf.want2xx(res, 200, "pre-reset login")
			res = wf.confirmPassword(oldPW)
			wf.want2xx(res, 201, "pre-reset confirm")

			// Bearer token issued before the reset.
			oldToken := s.Login("owner")
			res2 := s.JSON(http.MethodGet, "/api/me", oldToken, nil)
			s.WantStatusClass(res2, 200, "2xx")

			// Admin reset to a new password.
			newPW := "conf-reset-" + cases.NewUUID()
			s.Secrets.Add(newPW, "<redacted:password>")
			s.Mutate(runner.Mutation{Kind: runner.MutateResetPassword, Account: "owner", Password: newPW})

			// Pre-reset bearer token: baseline keeps it valid (hash-only
			// reset). Contract envelope allows 200 (baseline parity) or
			// 401 (if the op revokes tokens per §2 operator recovery).
			res2 = s.JSON(http.MethodGet, "/api/me", oldToken, nil)
			s.ExpectStatus(res2, 200, cases.StatusIn(200, 401),
				"post-reset old token: baseline 200 (survives); 401 also contract-legal (§2 revocation)")

			// Pre-reset session: still authenticated; new password
			// confirms, old password rejected.
			res = wf.confirmPassword(newPW)
			wf.want2xx(res, 201, "old session + new password confirm (baseline 201 — session survives hash-only reset)")
			res = wf.confirmPassword(oldPW)
			wf.want4xx(res, 422, "old session + old password confirm → 422")

			// The surviving session can still mint tokens (baseline:
			// password_confirmed_at persists). Contract envelope allows
			// 2xx or 401 (revoked session).
			res = wf.post("/tokens", map[string]any{"name": "post-reset-session"})
			wf.wantIn(res, 201, "{2xx-session-survives | 4xx-session-revoked}",
				[]int{200, 201, 202, 204, 400, 401, 403},
				"post-reset token issuance on old session (baseline 201; §2 revocation would give 401)")

			// Fresh login probes on a second jar (the first still holds
			// the live session).
			wf2 := newWebFlow(t, s, "-b")
			defer wf2.finish()
			wf2.csrfCookie()
			res = wf2.login(email, oldPW)
			wf2.want4xx(res, 422, "old password login after reset → 422")
			res = wf2.login(email, newPW)
			wf2.want2xx(res, 200, "new password login → 200 (recovery)")
			res = wf2.confirmPassword(newPW)
			wf2.want2xx(res, 201, "new password confirm")
			newToken, tres := wf2.issueToken("post-reset")
			wf2.want2xx(tres, 201, "post-reset token issuance")

			// Identity is stable across credential reset (§2 REQUIRED).
			meRes := s.JSON(http.MethodGet, "/api/me", newToken, nil)
			s.WantStatusClass(meRes, 200, "2xx")
			var me map[string]any
			s.DecodeJSON(meRes, &me)
			id, _ := me["id"].(float64)
			s.Assert(meRes.Step, "json",
				map[string]any{"id": acct.UserID},
				map[string]any{"id": me["id"]},
				int64(id) == acct.UserID,
				"post-reset login yields same account id (§2 identity stable)")
		},
	})
}
