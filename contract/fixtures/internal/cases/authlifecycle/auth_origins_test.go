package authlifecycle

import (
	"net/http"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthOriginRevocation covers origin revocation/restore
// (profile §11.6, §2 revocation semantics, §5.1/§5.2 idempotency):
// revoking an origin makes its uploads fail 403 while feed reads
// continue; restoring it lets the next idempotent POST /origins and
// uploads succeed again. Also covers the public DELETE
// /origins/{installation} surface and other-user origin denial.
func TestAuthOriginRevocation(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.origins.revocation",
		Category:   "auth",
		ProfileRef: "public-profile.md §11.6 origin revocation marker/restore, §2 upload-fail/feed-continue, §5.1 idempotent origins",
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
			oTok := s.Login("owner")
			mTok := s.Login("member")

			teamRepo, err := s.RepoPath("teamrepo")
			if err != nil {
				t.Fatalf("team repo: %v", err)
			}
			instO := cases.NewInstallationID()
			instM := cases.NewInstallationID()

			// Owner pairs + uploads a literal-source change (idempotent
			// replay candidate — minimal.src.json pins constant ids).
			s.Pair(oTok, "teamrepo", instO)
			srcReplay := s.SourceDocument("v1", "source/minimal.src.json", instO)
			res := postChanges(t, s, oTok, "teamrepo", instO, srcReplay)
			s.WantStatusClass(res, 200, "2xx")

			// Member reads the shared feed (all members read all origins).
			page := s.DownloadChanges(mTok, "teamrepo", 0)
			s.AssertFeedContiguous(page)
			if len(page.Changes) != 1 {
				t.Fatalf("cases %s: expected 1 seeded/uploaded change, got %d", s.ID, len(page.Changes))
			}

			// Revoke owner's origin via the admin channel.
			s.Mutate(runner.Mutation{Kind: runner.MutateRevokeOrigin, Repo: "teamrepo", Origin: instO})

			// Revoked origin: re-register → 403; uploads → 403; feed → 200.
			res = s.JSON(http.MethodPost, teamRepo+"/origins", oTok, map[string]any{"installation_id": instO})
			s.ExpectStatus(res, 403, cases.StatusIn(403, 404),
				"revoked origin re-register → 403 (baseline 403, §7.1)")
			srcNew := s.SourceDocument("v1", "source/minimal-uniq.src.json", instO)
			res = postChanges(t, s, oTok, "teamrepo", instO, srcNew)
			s.ExpectStatus(res, 403, cases.ExactStatus(403),
				"revoked origin uploads MUST fail 403 (§2/§11.6)")
			page = s.DownloadChanges(oTok, "teamrepo", 0)
			s.AssertFeedContiguous(page)
			s.WantStatusClass(page.Result, 200, "2xx")
			if len(page.Changes) != 1 {
				t.Fatalf("cases %s: feed changed after revoke: %d rows", s.ID, len(page.Changes))
			}

			// Member's own origin is unaffected: pair + upload.
			s.Pair(mTok, "teamrepo", instM)
			srcM := s.SourceDocument("v1", "source/minimal-uniq.src.json", instM)
			res = postChanges(t, s, mTok, "teamrepo", instM, srcM)
			s.WantStatusClass(res, 200, "2xx")

			// Public DELETE /origins/{installation}: member cannot revoke
			// owner's origin (needs manage → 403); owner can revoke
			// member's → 200 {"revoked":true}.
			res = s.JSON(http.MethodDelete, teamRepo+"/origins/"+instO, mTok, nil)
			s.ExpectStatus(res, 403, cases.StatusIn(403, 404),
				"member DELETE other's origin → 403 (manage-gated)")
			res = s.JSON(http.MethodDelete, teamRepo+"/origins/"+instM, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			// Member's now-revoked origin: uploads fail.
			srcM2 := s.SourceDocument("v1", "source/minimal-uniq.src.json", instM)
			res = postChanges(t, s, mTok, "teamrepo", instM, srcM2)
			s.ExpectStatus(res, 403, cases.ExactStatus(403),
				"publicly-revoked origin uploads → 403")

			// Admin restore owner's origin → next idempotent POST
			// /origins succeeds (§11.6 REQUIRED restore path).
			s.Mutate(runner.Mutation{Kind: runner.MutateRestoreOrigin, Repo: "teamrepo", Origin: instO})
			res = s.JSON(http.MethodPost, teamRepo+"/origins", oTok, map[string]any{"installation_id": instO})
			s.WantStatusClass(res, 200, "2xx")

			// Exact replay of the original upload → 200, no duplicate.
			res = postChanges(t, s, oTok, "teamrepo", instO, srcReplay)
			s.WantStatusClass(res, 200, "2xx")

			// Feed now holds exactly 2 changes: owner's replayed group +
			// member's first upload. The rejected probes never landed.
			page = s.DownloadChanges(oTok, "teamrepo", 0)
			s.AssertFeedContiguous(page)
			s.WantStatusClass(page.Result, 200, "2xx")
			if len(page.Changes) != 2 {
				t.Fatalf("cases %s: expected 2 feed rows after restore, got %d", s.ID, len(page.Changes))
			}
		},
	})
}
