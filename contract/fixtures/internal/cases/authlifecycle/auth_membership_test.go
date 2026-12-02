package authlifecycle

import (
	"net/http"
	"strings"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthMembershipRevocation covers admin-channel membership
// revocation/restore and the last-owner safeguard (profile §9, §11.7-adjacent
// governance): a revoked member loses org/repo access (404, non-member)
// while their account and personal org survive; restore brings access
// back; revoking the last owner is refused by the admin channel.
func TestAuthMembershipRevocation(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.membership.revocation",
		Category:   "auth",
		ProfileRef: "public-profile.md §9 last-owner safeguard, §11 admin mutations",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}, {Role: "member"}},
			Orgs: []runner.OrgSpec{{
				Ref:  "team",
				Kind: "shared",
				Members: []runner.OrgMemberSpec{
					{Account: "owner", Role: "owner"},
					{Account: "member", Role: "member"},
				},
			}},
			Repos: []runner.RepoSpec{{Ref: "teamrepo", Org: "team"}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			mTok := s.Login("member")
			oTok := s.Login("owner")

			teamOrg, err := s.OrgPath("team")
			if err != nil {
				t.Fatalf("team org: %v", err)
			}
			teamRepo, err := s.RepoPath("teamrepo")
			if err != nil {
				t.Fatalf("team repo: %v", err)
			}

			// Baseline access before revocation.
			res := s.JSON(http.MethodGet, teamOrg, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, teamRepo, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Revoke member's team membership via the admin channel.
			s.Mutate(runner.Mutation{Kind: runner.MutateRevokeMembership, Account: "member", Org: "team"})

			// Member is now a non-member → 404 on org/repo surface (§9).
			for _, p := range []struct {
				method, path string
				body         any
			}{
				{http.MethodGet, teamOrg, nil},
				{http.MethodGet, teamOrg + "/repos", nil},
				{http.MethodGet, teamRepo, nil},
				{http.MethodGet, teamRepo + "/changes?after=0", nil},
				{http.MethodGet, teamRepo + "/deletion", nil},
				{http.MethodPost, teamRepo + "/origins", map[string]any{"installation_id": cases.NewInstallationID()}},
			} {
				res := s.JSON(p.method, p.path, mTok, p.body)
				s.ExpectStatus(res, 404, cases.ExactStatus(404),
					"revoked member "+p.method+" "+p.path+" → 404 (non-member)")
			}

			// The account and its bearer token survive — revocation is
			// membership-scoped, not credential-scoped.
			res = s.JSON(http.MethodGet, "/api/me", mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			memberPersonal, err := s.OrgPath("member")
			if err != nil {
				t.Fatalf("member personal org: %v", err)
			}
			res = s.JSON(http.MethodGet, memberPersonal, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Owner unaffected.
			res = s.JSON(http.MethodGet, teamRepo, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Restore membership → access returns with manifest role.
			s.Mutate(runner.Mutation{Kind: runner.MutateRestoreMembership, Account: "member", Org: "team"})
			res = s.JSON(http.MethodGet, teamOrg, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, teamRepo, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Last-owner safeguard: owner is the sole owner of "team";
			// the admin channel MUST refuse to remove them (§9). The
			// mutation is expected to error — assert on the refusal and
			// on continued owner access.
			err = mutateErr(t, s, runner.Mutation{Kind: runner.MutateRevokeMembership, Account: "owner", Org: "team"})
			refused := err != nil && strings.Contains(strings.ToLower(err.Error()), "last owner")
			res = s.JSON(http.MethodGet, teamOrg, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			s.Assert(res.Step, "admin",
				map[string]any{"mutation": "revoke_membership owner", "expected": "refused (last owner)"},
				map[string]any{"error": errString(err)},
				refused,
				"last-owner removal refused by admin channel (§9 safeguard); owner retains access")
			res = s.JSON(http.MethodGet, teamRepo+"/deletion", oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
		},
	})
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}
