package authlifecycle

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthDiscoveryIsolation covers J7 discovery plus the §9
// unauthorized/forbidden/not-found distinction and §11.9 member
// allowances: an outsider sees only their own orgs and gets 404 on
// everything else; a member reads/uploads/creates but cannot delete;
// cross-tenant repo ids under the wrong org path are 404.
func TestAuthDiscoveryIsolation(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.discovery.isolation",
		Category:   "auth",
		ProfileRef: "public-profile.md §4 J7 discovery, §9 authz 403/404, §11.9 member allowances",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{
				{Role: "owner"}, {Role: "member"}, {Role: "outsider"},
			},
			Orgs: []runner.OrgSpec{{
				Ref:  "team",
				Kind: "shared",
				Members: []runner.OrgMemberSpec{
					{Account: "owner", Role: "owner"},
					{Account: "member", Role: "member"},
				},
			}},
			Repos: []runner.RepoSpec{
				{Ref: "teamrepo", Org: "team"},
				{Ref: "personalrepo", Org: "owner"},
			},
		},
		Run: func(t *testing.T, s *cases.Session) {
			oTok := s.Login("owner")
			mTok := s.Login("member")
			xTok := s.Login("outsider")

			teamOrg, err := s.OrgPath("team")
			if err != nil {
				t.Fatalf("team org path: %v", err)
			}
			ownerPersonal, err := s.OrgPath("owner")
			if err != nil {
				t.Fatalf("owner personal org path: %v", err)
			}
			memberPersonal, err := s.OrgPath("member")
			if err != nil {
				t.Fatalf("member personal org path: %v", err)
			}
			teamRepo, err := s.RepoPath("teamrepo")
			if err != nil {
				t.Fatalf("team repo path: %v", err)
			}
			personalRepo, err := s.RepoPath("personalrepo")
			if err != nil {
				t.Fatalf("personal repo path: %v", err)
			}
			instM := cases.NewInstallationID()
			absentDigest := strings.Repeat("b", 64)

			// ---- outsider: 404 on every team/personal-org surface ----
			outsiderProbes := []struct {
				method, path string
				body         any
			}{
				{http.MethodGet, teamOrg, nil},
				{http.MethodGet, teamOrg + "/repos", nil},
				{http.MethodGet, ownerPersonal, nil},
				{http.MethodGet, memberPersonal, nil},
				{http.MethodGet, teamRepo, nil},
				{http.MethodGet, teamRepo + "/changes?after=0", nil},
				{http.MethodGet, teamRepo + "/deletion", nil},
				{http.MethodDelete, teamRepo, nil},
				{http.MethodPost, teamRepo + "/origins", map[string]any{"installation_id": instM}},
				{http.MethodPost, teamRepo + "/changes", map[string]any{"changes": []any{map[string]any{
					"version": 1, "installation_id": instM, "group_id": cases.NewULID(),
					"source_repo_id": cases.NewULID(), "source": "{}",
				}}}},
				{http.MethodGet, teamRepo + "/blobs/" + absentDigest, nil},
				{http.MethodPut, teamRepo + "/blobs/" + absentDigest + "?length=1", nil},
				{http.MethodPost, teamOrg + "/repos", map[string]any{
					"name": "outsider repo", "slug": "outsider-" + strings.ToLower(cases.NewULID()[:12]),
					"creation_key": cases.NewUUID(),
				}},
				{http.MethodGet, personalRepo, nil},
			}
			for _, p := range outsiderProbes {
				var res *runner.Result
				if p.method == http.MethodPut {
					res = s.Raw(p.method, p.path, xTok, []byte("x"), "application/octet-stream")
				} else {
					res = s.JSON(p.method, p.path, xTok, p.body)
				}
				s.ExpectStatus(res, 404, cases.ExactStatus(404),
					fmt.Sprintf("outsider %s %s → 404 (non-member, §9)", p.method, p.path))
			}

			// Outsider discovery sees ONLY their own personal org.
			res := s.JSON(http.MethodGet, "/api/organizations", xTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			var page struct {
				Data        []map[string]any `json:"data"`
				NextPageURL any              `json:"next_page_url"`
			}
			s.DecodeJSON(res, &page)
			outsiderOrg := s.Account("outsider").PersonalOrgID
			ok := len(page.Data) == 1
			ids := []string{}
			for _, o := range page.Data {
				if id, _ := o["id"].(string); id != "" {
					ids = append(ids, id)
					if id != outsiderOrg {
						ok = false
					}
				}
			}
			s.Assert(res.Step, "json",
				map[string]any{"org_ids": []string{outsiderOrg}},
				map[string]any{"org_ids": ids, "count": len(page.Data)},
				ok && page.NextPageURL == nil,
				"outsider org list contains only own personal org, next_page_url null-terminated (§4 J7)")

			// ---- member: reads, feed, origin register, repo create ----
			res = s.JSON(http.MethodGet, teamOrg, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, teamRepo, mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, teamRepo+"/changes?after=0", mTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Member registers own origin (idempotent re-POST → 200).
			res = s.JSON(http.MethodPost, teamRepo+"/origins", mTok, map[string]any{"installation_id": instM})
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodPost, teamRepo+"/origins", mTok, map[string]any{"installation_id": instM})
			s.WantStatusClass(res, 200, "2xx")

			// Member creates a repo in the shared org (§11.9 REQUIRED).
			memberSlug := "member-" + strings.ToLower(cases.NewULID()[:12])
			res = s.JSON(http.MethodPost, teamOrg+"/repos", mTok, map[string]any{
				"name": "Member Repo", "slug": memberSlug, "creation_key": cases.NewUUID(),
			})
			s.WantStatusClass(res, 201, "2xx")

			// Member lacks manage → delete surface is 403 (§9 REQUIRED).
			res = s.JSON(http.MethodGet, teamRepo+"/deletion", mTok, nil)
			s.ExpectStatus(res, 403, cases.ExactStatus(403),
				"member deletion preview → 403 (lacks manage, §9)")
			res = s.JSON(http.MethodDelete, teamRepo, mTok, nil)
			s.ExpectStatus(res, 403, cases.ExactStatus(403),
				"member DELETE repo → 403 (§9)")

			// Member is not in owner's personal org / repo.
			res = s.JSON(http.MethodGet, ownerPersonal, mTok, nil)
			s.ExpectStatus(res, 404, cases.ExactStatus(404), "member→owner personal org 404")
			res = s.JSON(http.MethodGet, personalRepo, mTok, nil)
			s.ExpectStatus(res, 404, cases.ExactStatus(404), "member→owner personal repo 404")

			// Absent blob is indistinguishable from unauthorized → 404
			// for BOTH member and outsider (§11.5 wait-state ambiguity).
			res = s.JSON(http.MethodGet, teamRepo+"/blobs/"+absentDigest, mTok, nil)
			s.ExpectStatus(res, 404, cases.ExactStatus(404), "absent blob → 404 (wait-state)")

			// ---- owner: personal org access + cross-tenant 404 ----
			res = s.JSON(http.MethodGet, ownerPersonal, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, personalRepo, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			res = s.JSON(http.MethodGet, teamRepo+"/deletion", oTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// Cross-tenant: team repo id under owner's personal org path
			// and vice versa → scoped binding 404 (§9 REQUIRED).
			cross1, err := s.RepoPathIn("owner", "teamrepo")
			if err != nil {
				t.Fatalf("cross path 1: %v", err)
			}
			res = s.JSON(http.MethodGet, cross1, oTok, nil)
			s.ExpectStatus(res, 404, cases.ExactStatus(404), "team repo under personal org path → 404")
			cross2, err := s.RepoPathIn("team", "personalrepo")
			if err != nil {
				t.Fatalf("cross path 2: %v", err)
			}
			res = s.JSON(http.MethodGet, cross2, oTok, nil)
			s.ExpectStatus(res, 404, cases.ExactStatus(404), "personal repo under team org path → 404")

			// Origin owned by member: owner re-POST same installation →
			// 403 (other-user origin, §5.2/§7.1); member re-POST → 200.
			res = s.JSON(http.MethodPost, teamRepo+"/origins", oTok, map[string]any{"installation_id": instM})
			s.ExpectStatus(res, 403, cases.StatusIn(403, 404),
				"other-user origin re-register → 403 (baseline 403)")

			// Member's org list: team + own personal, NOT owner's.
			res = s.JSON(http.MethodGet, "/api/organizations", mTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			s.DecodeJSON(res, &page)
			ok = true
			for _, o := range page.Data {
				if id, _ := o["id"].(string); id == s.Account("owner").PersonalOrgID {
					ok = false
				}
			}
			s.Assert(res.Step, "json", "member org list excludes owner's personal org",
				len(page.Data), ok, "member discovery scoped to own memberships")
		},
	})
}
