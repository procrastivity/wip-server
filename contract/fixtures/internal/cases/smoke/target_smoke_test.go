// Package smoke hosts the required end-to-end smoke case: it proves the
// whole skeleton pipeline — adapter Start, scenario Provision, the J1
// login wire sequence, a contract assertion, evidence capture, adapter
// Stop — against the real pinned cloud baseline (§5.6, task spec).
//
// Run:
//
//	cd contract/fixtures
//	WIP_CONFORMANCE_TARGET=cloud-baseline \
//	  /tmp/wip-exchange-env.sh go test -count=1 ./internal/cases/smoke/ -v
package smoke

import (
	"os"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

func TestMain(m *testing.M) { os.Exit(cases.Main(m)) }

// TestSmokeAPIme exercises the minimal real path: provision one account,
// log in through the J1 sequence, and assert GET /api/me returns the
// provisioned numeric user id (profile §11.10).
func TestSmokeAPIme(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "smoke.api-me",
		Category:   "smoke",
		ProfileRef: "contract/profile/public-profile.md §11.10",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}},
		},
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")

			res := s.API("GET", "/api/me", token, nil)
			s.WantStatusClass(res, 200, "2xx")

			var me map[string]any
			s.DecodeJSON(res, &me)
			id, ok := me["id"].(float64)
			want := float64(s.Account("owner").UserID)
			s.Assert(res.Step, "json", want, me["id"], ok && id == want,
				"/api/me id is the provisioned numeric user id (§11.10)")
		},
	})
}
