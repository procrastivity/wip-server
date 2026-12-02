// Package authlifecycle holds black-box conformance cases for the
// AUTHENTICATION / DISCOVERY / LIFECYCLE area of the wip-server public
// API contract (contract/profile/public-profile.md §3, §4 J1–J8, J12,
// J13, §9–§11). Cases run against the live disposable baseline via the
// frozen cases.Session API; this package adds only local helpers for
// the web-session surface the Session API does not expose.
package authlifecycle

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// TestMain delegates harness lifecycle (target load, adapter start/stop,
// evidence run record, secret scan) to the frozen cases package.
func TestMain(m *testing.M) {
	cases.Main(m)
}

// pathSafe mirrors the client's destination-ID rule (client §4): ids
// interpolated into request paths must not carry path/query/fragment
// or whitespace characters.
func pathSafe(id string) bool {
	return id != "" && !strings.ContainsAny(id, "/?#%\\ \t\n\r")
}

// setCookieNames extracts cookie names from Set-Cookie response headers
// for header assertions (values stay redacted in evidence).
func setCookieNames(values []string) []string {
	names := make([]string, 0, len(values))
	for _, sc := range values {
		name, _, _ := strings.Cut(sc, "=")
		names = append(names, strings.TrimSpace(name))
	}
	return names
}

func hasCookieName(names []string, want string) bool {
	for _, n := range names {
		if strings.EqualFold(n, want) {
			return true
		}
	}
	return false
}

// mutateErr invokes the adapter mutation channel directly and returns
// its error instead of fataling — used where a mutation is EXPECTED to
// be refused (e.g. last-owner protection, profile §9). Successful
// mutations should go through s.Mutate.
func mutateErr(t *testing.T, s *cases.Session, op runner.Mutation) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return s.Adapter.Mutate(ctx, s.Target, s.Manifest, op)
}
