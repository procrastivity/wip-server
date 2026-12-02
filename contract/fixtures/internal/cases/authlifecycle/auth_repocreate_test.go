package authlifecycle

import (
	"net/http"
	"strings"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestAuthRepoCreateIdempotency covers J12 repo creation
// (profile §4 J12, §5.1/§5.2, §8 normalization, §11.9 member
// allowance): creation_key replay returns the same repo, key/payload
// conflicts and slug collisions are explicit, validation failures are
// definitive, and members may create.
func TestAuthRepoCreateIdempotency(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "auth.repos.create-idempotency",
		Category:   "lifecycle",
		ProfileRef: "public-profile.md §4 J12 repo create, §5.1 idempotent create, §5.2 conflicts, §8 normalization, §11.9",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{
				{Role: "owner"}, {Role: "member"}, {Role: "member2"},
			},
			Orgs: []runner.OrgSpec{{
				Ref:  "team",
				Kind: "shared",
				Members: []runner.OrgMemberSpec{
					{Account: "owner", Role: "owner"},
					{Account: "member", Role: "member"},
					{Account: "member2", Role: "member"},
				},
			}},
			Repos: []runner.RepoSpec{{Ref: "created", Org: "team", ViaAPI: true}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			oTok := s.Login("owner")
			mTok := s.Login("member")
			m2Tok := s.Login("member2")

			teamOrg, err := s.OrgPath("team")
			if err != nil {
				t.Fatalf("team org: %v", err)
			}
			createURL := teamOrg + "/repos"

			key := cases.NewUUID()
			slug := "repo-" + strings.ToLower(cases.NewULID()[:12])
			payload := map[string]any{
				"name":         "Idempotent Repo",
				"slug":         slug,
				"creation_key": key,
			}

			// First create → 201, capture server-minted id.
			res := s.JSON(http.MethodPost, createURL, oTok, payload)
			s.WantStatusClass(res, 201, "2xx")
			var created struct {
				ID string `json:"id"`
			}
			s.DecodeJSON(res, &created)
			if !pathSafe(created.ID) {
				t.Fatalf("cases %s: created repo id not path-safe: %q", s.ID, created.ID)
			}
			// Record the API-created repo in the manifest so RepoPath works.
			s.Manifest.Repos["created"] = runner.RepoEntry{
				Ref: "created", ID: created.ID, Org: "team", Slug: slug, Origin: "api",
			}
			repoPath, err := s.RepoPath("created")
			if err != nil {
				t.Fatalf("created repo path: %v", err)
			}

			// Exact replay (same key + identical payload) → 200, same id.
			res = s.JSON(http.MethodPost, createURL, oTok, payload)
			s.WantStatusClass(res, 200, "2xx")
			var replay struct {
				ID string `json:"id"`
			}
			s.DecodeJSON(res, &replay)
			s.Assert(res.Step, "json",
				map[string]any{"id": created.ID},
				map[string]any{"id": replay.ID},
				replay.ID == created.ID,
				"creation_key replay returns same repo, no duplicate (§5.1)")

			// Replay with explicit remote_url:null → still identical
			// (normalized payload equality, §8).
			payloadNull := map[string]any{
				"name": "Idempotent Repo", "slug": slug,
				"creation_key": key, "remote_url": nil,
			}
			res = s.JSON(http.MethodPost, createURL, oTok, payloadNull)
			s.WantStatusClass(res, 200, "2xx")

			// Same key + different payload → explicit conflict.
			for _, diff := range []map[string]any{
				{"name": "Different Name", "slug": slug, "creation_key": key},
				{"name": "Idempotent Repo", "slug": "other-" + strings.ToLower(cases.NewULID()[:12]), "creation_key": key},
			} {
				res = s.JSON(http.MethodPost, createURL, oTok, diff)
				s.ExpectStatus(res, 409, cases.StatusIn(409, 422),
					"creation_key + different payload → conflict (baseline 409, §5.2)")
			}

			// Different key + taken slug → conflict.
			res = s.JSON(http.MethodPost, createURL, oTok, map[string]any{
				"name": "Slug Thief", "slug": slug, "creation_key": cases.NewUUID(),
			})
			s.ExpectStatus(res, 409, cases.StatusIn(409, 422),
				"slug taken → conflict (baseline 409; client also accepts 422)")

			// Validation failures → definitive no-create (409/422 set).
			for _, bad := range []map[string]any{
				{"name": "No Key", "slug": "nokey-" + strings.ToLower(cases.NewULID()[:12])},                                                               // missing creation_key
				{"name": "Bad Key", "slug": "badkey-" + strings.ToLower(cases.NewULID()[:12]), "creation_key": "not-a-uuid"},                               // invalid key
				{"slug": "noname-" + strings.ToLower(cases.NewULID()[:12]), "creation_key": cases.NewUUID()},                                               // missing name
				{"name": "Prohibited", "slug": "prohib-" + strings.ToLower(cases.NewULID()[:12]), "creation_key": cases.NewUUID(), "organization_id": "x"}, // prohibited field
				{"name": "Bad Slug!", "slug": "Bad_Slug!", "creation_key": cases.NewUUID()},                                                                // slug regex
			} {
				res = s.JSON(http.MethodPost, createURL, oTok, bad)
				s.ExpectStatus(res, 422, cases.StatusIn(409, 422),
					"invalid create payload → definitive no-create (baseline 422)")
			}

			// No duplicates: exactly one repo with our slug exists.
			res = s.JSON(http.MethodGet, teamOrg+"/repos", oTok, nil)
			s.WantStatusClass(res, 200, "2xx")
			var list struct {
				Data []map[string]any `json:"data"`
			}
			s.DecodeJSON(res, &list)
			count := 0
			for _, r := range list.Data {
				if sl, _ := r["slug"].(string); sl == slug {
					count++
				}
			}
			s.Assert(res.Step, "json", 1, count, count == 1,
				"exactly one repo with created slug; replays/conflicts must not duplicate (§5.1)")

			// Created repo is retrievable (J8 revalidation: any 2xx + JSON).
			res = s.JSON(http.MethodGet, repoPath, oTok, nil)
			s.WantStatusClass(res, 200, "2xx")

			// remote_url normalization pin (§8 baseline): scheme/case/.git
			// normalized to host/path.
			res = s.JSON(http.MethodPost, createURL, oTok, map[string]any{
				"name": "Remote Repo", "slug": "remote-" + strings.ToLower(cases.NewULID()[:12]),
				"remote_url": "HTTPS://GitHub.com/Example/Demo.git/", "creation_key": cases.NewUUID(),
			})
			s.WantStatusClass(res, 201, "2xx")
			var remote struct {
				RemoteURL string `json:"remote_url"`
			}
			s.DecodeJSON(res, &remote)
			s.Assert(res.Step, "json",
				"github.com/Example/Demo",
				remote.RemoteURL,
				remote.RemoteURL == "github.com/Example/Demo",
				"remote_url normalized host-lowercase, scheme/.git stripped (§8 baseline)")

			// Member allowance (§11.9 REQUIRED): member creates in team.
			res = s.JSON(http.MethodPost, createURL, mTok, map[string]any{
				"name": "Member Created", "slug": "mcreate-" + strings.ToLower(cases.NewULID()[:12]),
				"creation_key": cases.NewUUID(),
			})
			s.WantStatusClass(res, 201, "2xx")

			// Cross-account key replay: member2 replays member's exact
			// key+payload → org-scoped dedup returns same repo (§5.1).
			memberKey := cases.NewUUID()
			memberSlug := "sharedkey-" + strings.ToLower(cases.NewULID()[:12])
			memberPayload := map[string]any{
				"name": "Shared Key Repo", "slug": memberSlug, "creation_key": memberKey,
			}
			res = s.JSON(http.MethodPost, createURL, mTok, memberPayload)
			s.WantStatusClass(res, 201, "2xx")
			var mCreated struct {
				ID string `json:"id"`
			}
			s.DecodeJSON(res, &mCreated)
			res = s.JSON(http.MethodPost, createURL, m2Tok, memberPayload)
			s.WantStatusClass(res, 200, "2xx")
			var mReplay struct {
				ID string `json:"id"`
			}
			s.DecodeJSON(res, &mReplay)
			s.Assert(res.Step, "json",
				map[string]any{"id": mCreated.ID},
				map[string]any{"id": mReplay.ID},
				mReplay.ID == mCreated.ID,
				"creation_key dedup is org-scoped, not user-scoped (baseline)")
		},
	})
}
