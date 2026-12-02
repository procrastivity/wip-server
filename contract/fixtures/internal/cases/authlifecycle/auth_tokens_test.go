package authlifecycle

import (
	"net/http"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
)

// TestAuthTokenLifecycle covers J6 token issuance/use/revocation and
// the recovery journey (profile §2, §4 J5–J6): multiple coexisting
// tokens, stable identity, self-revocation via DELETE /api/token, and
// re-login as the recovery path.
func TestAuthTokenLifecycle(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.tokens.lifecycle",
		Category:   "auth",
		ProfileRef: "public-profile.md §2 identity/recovery, §4 J5–J6 token lifecycle",
		Scenario:   cases.SingleAccount{Role: "owner"},
		Run: func(t *testing.T, s *cases.Session) {
			acct := s.Account("owner")

			token1 := s.Login("owner")
			token2 := s.Login("owner")

			// Both tokens authenticate; /api/me id is stable across them.
			var uid1, uid2 int64
			for i, tok := range []string{token1, token2} {
				res := s.JSON(http.MethodGet, "/api/me", tok, nil)
				s.WantStatusClass(res, 200, "2xx")
				var me map[string]any
				s.DecodeJSON(res, &me)
				id, ok := me["id"].(float64)
				if !ok {
					t.Fatalf("cases %s: /api/me id not numeric: %v", s.ID, me["id"])
				}
				if i == 0 {
					uid1 = int64(id)
				} else {
					uid2 = int64(id)
				}
			}
			s.Assert(s.LastStep(), "json",
				map[string]any{"user_id": acct.UserID},
				map[string]any{"uid1": uid1, "uid2": uid2},
				uid1 == acct.UserID && uid2 == acct.UserID && uid1 == uid2,
				"both tokens resolve to the same stable account id (§2)")

			// DELETE /api/token revokes exactly the presented token (§2/J6).
			res := s.JSON(http.MethodDelete, "/api/token", token1, nil)
			s.WantStatusClass(res, 204, "2xx") // baseline 204; any 2xx contract-legal

			res = s.JSON(http.MethodGet, "/api/me", token1, nil)
			s.ExpectStatus(res, 401, cases.ExactStatus(401),
				"revoked token MUST fail 401 on every /api/* route (§2)")

			// token2 unaffected — self-only revocation.
			res = s.JSON(http.MethodGet, "/api/me", token2, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Re-revoking a dead token: client tolerates 401 (already
			// revoked) or success.
			res = s.JSON(http.MethodDelete, "/api/token", token1, nil)
			s.ExpectStatus(res, 401, cases.StatusIn(200, 201, 202, 204, 401),
				"repeat DELETE /api/token tolerated (baseline 401)")

			// Recovery: re-login issues a fresh working token for the
			// same identity (§2 — clients recover by re-running J1).
			token3 := s.Login("owner")
			res = s.JSON(http.MethodGet, "/api/me", token3, nil)
			s.WantStatusClass(res, 200, "2xx")
			var me map[string]any
			s.DecodeJSON(res, &me)
			id, _ := me["id"].(float64)
			s.Assert(res.Step, "json",
				map[string]any{"id": acct.UserID},
				map[string]any{"id": me["id"]},
				int64(id) == acct.UserID,
				"re-login recovery yields same account id")
		},
	})
}
