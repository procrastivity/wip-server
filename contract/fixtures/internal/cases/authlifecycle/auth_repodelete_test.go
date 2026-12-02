package authlifecycle

import (
	"net/http"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthRepoDeletion covers J13 repo deletion (profile §4 J13,
// §11.2 preview echo/counts, §11.3 repeat-delete 404, §9 owner-gating):
// preview echoes the repo id with accurate change/origin counts,
// members get 403, owner DELETE returns exactly 204, and every
// post-delete access is 404 while siblings survive.
func TestAuthRepoDeletion(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.repos.deletion",
		Category:   "lifecycle",
		ProfileRef: "public-profile.md §4 J13 repo deletion, §11.2 preview, §11.3 repeat-delete, §9 owner-gate",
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
			Repos: []runner.RepoSpec{
				{Ref: "victim", Org: "team"},
				{Ref: "sibling", Org: "team"},
			},
			FeedRows:  map[string]int{"victim": 2},
			BlobSeeds: []runner.BlobSeed{{RepoRole: "victim", Variant: runner.SeedValid, ByteLen: 64}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			oTok := s.Login("owner")
			mTok := s.Login("member")

			victimPath, err := s.RepoPath("victim")
			if err != nil {
				t.Fatalf("victim path: %v", err)
			}
			siblingPath, err := s.RepoPath("sibling")
			if err != nil {
				t.Fatalf("sibling path: %v", err)
			}
			victimID := s.Manifest.Repos["victim"].ID

			// Preview: 200, repo.id echo-match, accurate change/origin
			// counts (§11.2 REQUIRED). FeedRows seeds 2 changes + 1 origin;
			// BlobSeeds adds 1 blob (blobs count is incidental — not
			// asserted per §11.2).
			res := s.JSON(http.MethodGet, victimPath+"/deletion", oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			var preview struct {
				Repo struct {
					ID string `json:"id"`
				} `json:"repo"`
				Changes int `json:"changes"`
				Origins int `json:"origins"`
			}
			s.DecodeJSON(res, &preview)
			s.Assert(res.Step, "json",
				map[string]any{"repo.id": victimID, "changes": 2, "origins": 1},
				map[string]any{"repo.id": preview.Repo.ID, "changes": preview.Changes, "origins": preview.Origins},
				preview.Repo.ID == victimID && preview.Changes == 2 && preview.Origins == 1,
				"deletion preview echoes repo id with accurate change/origin counts (§11.2)")

			// Member lacks manage → preview + delete are 403 (§9).
			res = s.JSON(http.MethodGet, victimPath+"/deletion", mTok, nil)
			s.ExpectStatus(res, 403, cases.ExactStatus(403), "member deletion preview → 403")
			res = s.JSON(http.MethodDelete, victimPath, mTok, nil)
			s.ExpectStatus(res, 403, cases.ExactStatus(403), "member DELETE → 403")

			// Repo survives member attempts.
			res = s.JSON(http.MethodGet, victimPath, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Owner DELETE → exactly 204 (§11.3 REQUIRED exact).
			res = s.JSON(http.MethodDelete, victimPath, oTok, nil)
			s.ExpectStatus(res, 204, cases.ExactStatus(204),
				"DELETE repo → exactly 204 (§11.3)")

			// Post-delete: every access path is 404 for both roles.
			for _, p := range []struct {
				method, path, bearer string
			}{
				{http.MethodGet, victimPath, oTok},
				{http.MethodGet, victimPath + "/deletion", oTok},
				{http.MethodGet, victimPath + "/changes?after=0", oTok},
				{http.MethodDelete, victimPath, oTok}, // repeat delete → 404 (§11.3 wart REQUIRED)
				{http.MethodGet, victimPath, mTok},
				{http.MethodDelete, victimPath, mTok},
			} {
				res := s.JSON(p.method, p.path, p.bearer, nil)
				s.ExpectStatus(res, 404, cases.ExactStatus(404),
					"post-delete "+p.method+" "+p.path+" → 404")
			}

			// Sibling repo unaffected.
			res = s.JSON(http.MethodGet, siblingPath, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, siblingPath, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, siblingPath+"/deletion", oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			var sibPrev struct {
				Changes int `json:"changes"`
				Origins int `json:"origins"`
			}
			s.DecodeJSON(res, &sibPrev)
			s.Assert(res.Step, "json",
				map[string]any{"changes": 0, "origins": 0},
				map[string]any{"changes": sibPrev.Changes, "origins": sibPrev.Origins},
				sibPrev.Changes == 0 && sibPrev.Origins == 0,
				"unseeded sibling previews zero counts")
		},
	})
}
