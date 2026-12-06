package clientjourneys

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

func TestDeterministicOverlapConformance(t *testing.T) {
	for _, name := range []string{"reader-publication", "deletion"} {
		t.Run(name, func(t *testing.T) {
			cases.Run(t, cases.Spec{
				ID: "current." + name + "-overlap", Category: "current-wire",
				ProfileRef: "current committed feed and Repo deletion with observed backend overlap",
				Requires:   []string{"provision"},
				Scenario: runner.ScenarioSpec{
					Accounts: []runner.AccountSpec{{Role: "owner"}},
					Orgs:     []runner.OrgSpec{{Ref: "team", Kind: "shared", Members: []runner.OrgMemberSpec{{Account: "owner", Role: "owner"}}}},
					Repos:    []runner.RepoSpec{{Ref: "target", Org: "team"}, {Ref: "sibling", Org: "team"}},
				},
				Run: func(t *testing.T, s *cases.Session) {
					if name == "deletion" {
						checkDeletionRaces(t, s, true)
					} else {
						checkReaderPublication(t, s, true)
					}
				},
			})
		})
	}
}

// Unlike concurrentCalls, success requires backend entry AND actual blocked
// peers while one real handler is held inside an uncommitted transaction.
// Header tags select observation only; URLs, bodies and wire assertions match.
func overlappingCalls(t *testing.T, s *cases.Session, token, mode string, writer int, calls ...concurrentCall) []*runner.Result {
	t.Helper()
	adapter, ok := s.Adapter.(runner.OverlapAdapter)
	if !ok {
		t.Fatal("adapter has no deterministic overlap probe")
	}
	ids := make([]string, len(calls))
	var peers []string
	for i := range calls {
		ids[i] = cases.NewUUID()
		if i != writer {
			peers = append(peers, ids[i])
		}
	}
	hold, err := adapter.ArmOverlap(s.Target, ids[writer], mode)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	results := make([]*runner.Result, len(calls))
	completed := make(chan int, len(calls))
	var done sync.WaitGroup
	launch := func(i int) {
		done.Add(1)
		go func() {
			defer done.Done()
			call := calls[i]
			results[i] = s.JSON(call.method, call.path, token, call.body, http.Header{"X-Wip-Conformance-Request": []string{ids[i]}})
			completed <- i
		}()
	}
	// Release even on a failed observation, then drain every started request
	// before the case recorder can close. No goroutine writes late evidence.
	defer func() {
		if err := hold.Release(); err != nil {
			t.Errorf("release overlap: %v", err)
		}
		done.Wait()
	}()
	launch(writer)
	if err := hold.WaitHeld(ctx); err != nil {
		t.Fatalf("%s never held in transaction: %v", mode, err)
	}
	for i := range calls {
		if i != writer {
			launch(i)
		}
	}
	observation, err := hold.WaitBlocked(ctx, peers)
	if err != nil {
		t.Fatalf("%s backend overlap not established: %v; observation=%v", mode, err, observation)
	}
	select {
	case i := <-completed:
		t.Fatalf("request %d completed before transaction release", i)
	default:
	}
	if err := hold.Release(); err != nil {
		t.Fatal(err)
	}
	done.Wait()
	s.Assert(results[writer].Step, "deterministic-overlap", "all peers entered backend and blocked behind held transaction", observation, true, "positive backend observation before release; peer order after release is unconstrained")
	t.Logf("held %s; observed %d blocked peers: %v", mode, len(peers), observation)
	return results
}
