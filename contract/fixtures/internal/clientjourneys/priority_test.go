package clientjourneys

import (
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// These current-wire cases deliberately do not use the historical v1 helpers.
func TestSharedPriorityConformance(t *testing.T) {
	for _, test := range []struct {
		name string
		run  func(*testing.T, *cases.Session)
	}{
		{"creation-identity", creationIdentity},
		{"reader-publication-attempts", readerPublication},
		{"deletion-race-attempts", deletionRaces},
	} {
		t.Run(test.name, func(t *testing.T) {
			cases.Run(t, cases.Spec{
				ID: "current." + test.name, Category: "current-wire",
				ProfileRef: "current creation identity, committed feed and Repo deletion contract",
				Requires:   []string{"provision"},
				Scenario: runner.ScenarioSpec{
					Accounts: []runner.AccountSpec{{Role: "owner"}},
					Orgs:     []runner.OrgSpec{{Ref: "team", Kind: "shared", Members: []runner.OrgMemberSpec{{Account: "owner", Role: "owner"}}}},
					Repos:    []runner.RepoSpec{{Ref: "target", Org: "team"}, {Ref: "sibling", Org: "team"}},
				},
				Run: test.run,
			})
		})
	}
}

func creationIdentity(t *testing.T, s *cases.Session) {
	token := s.Login("owner")
	base, _ := s.OrgPath("team")
	base += "/repos"
	key := cases.NewUUID()
	original := fmt.Sprintf(`{"name":"01","slug":"02","creation_key":%q}`, key)
	res := s.Raw("POST", base, token, []byte(original), "application/json")
	s.WantStatusExact(res, 201, "numeric-looking metadata is accepted as strings")
	var created map[string]any
	s.DecodeJSON(res, &created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatal("missing created identity")
	}
	check := func(res *runner.Result, remote any) {
		s.WantStatusExact(res, 200, "same identity and current metadata")
		var got map[string]any
		s.DecodeJSON(res, &got)
		_, hasRemote := got["remote_url"]
		ok := hasRemote && got["id"] == id && got["name"] == "01" && got["slug"] == "02" && got["organization_id"] == s.Manifest.Orgs["team"].ID && got["remote_url"] == remote
		s.Assert(res.Step, "creation-identity", map[string]any{"id": id, "remote_url": remote, "name": "01", "slug": "02"}, got, ok, "retry preserves exact string metadata and never rolls back current remote")
	}
	for _, changed := range []map[string]any{
		{"name": "1", "slug": "02", "creation_key": key},
		{"name": "01", "slug": "2", "creation_key": key},
	} {
		s.WantStatusExact(s.JSON("POST", base, token, changed), 409, "numeric-looking strings are not equivalent")
	}
	// The same wire object in another key order must replay. This does not
	// mutate persisted JSON representation (that remains a native DB test).
	reordered := fmt.Sprintf(`{"creation_key":%q,"slug":"02","name":"01","remote_url":null}`, key)
	check(s.Raw("POST", base, token, []byte(reordered), "application/json"), nil)
	path := base + "/" + id
	remote := "example.test/team/work"
	check(s.JSON("PATCH", path, token, map[string]any{"remote_url": remote}), remote)
	check(s.Raw("POST", base, token, []byte(original), "application/json"), remote)
	check(s.Raw("POST", base, token, []byte(reordered), "application/json"), remote)
	// A shared remote is not identity, even inside the same organization.
	second := s.JSON("POST", base, token, map[string]any{"name": "Other", "slug": "other", "creation_key": cases.NewUUID(), "remote_url": remote})
	s.WantStatusExact(second, 201, "shared remote permits distinct Repo")
	var other map[string]any
	s.DecodeJSON(second, &other)
	s.Assert(second.Step, "distinct-identity", "nonempty different ID", other["id"], other["id"] != nil && other["id"] != "" && other["id"] != id, "remote does not merge independent Repos")
	check(s.JSON("PATCH", path, token, map[string]any{"remote_url": nil}), nil)
	check(s.Raw("POST", base, token, []byte(original), "application/json"), nil)
	check(s.JSON("GET", path, token, nil), nil)
	// Conflicts and retries must not have inserted any extra identities.
	list := s.JSON("GET", base, token, nil)
	s.WantStatusExact(list, 200, "Repo listing")
	var page struct {
		Data []map[string]any `json:"data"`
	}
	s.DecodeJSON(list, &page)
	s.Assert(list.Step, "repo-count", 4, len(page.Data), len(page.Data) == 4, "two provisioned and two API-created Repos only")
}

type currentChange struct {
	Version    int    `json:"version"`
	Publisher  string `json:"publisher_id"`
	Group      string `json:"group_id"`
	SourceRepo string `json:"source_repo_id"`
	Source     string `json:"source"`
}

func newCurrentChange(publisher, group string) currentChange {
	// Fixed valid ULIDs avoid relying on the historical ULID generator.
	repo := "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	source := fmt.Sprintf(" \t"+`{"Version":2,"PublisherID":%q,"Actions":[{"Event":{"ID":%q,"Type":"matter.created","OccurredAt":"2026-01-01T00:00:00Z","Actor":"human","Causation":%q,"Correlation":%q,"Repo":%q,"Clone":"","Worktree":"","Subject":"01ARZ3NDEKTSV4RRFFQ69G5FAX","Payload":{"fixture":"asymmetric λ"}},"Baseline":"","Parent":"","Ancestors":null}]}`+"\r\n", publisher, group, group, group, repo)
	return currentChange{2, publisher, group, repo, source}
}

type concurrentCall struct {
	method, path string
	body         any
}

// A start barrier synchronizes client launches, NOT backend lock acquisition.
// Results retain launch order; all assertions run on the test goroutine.
func concurrentCalls(s *cases.Session, token string, calls ...concurrentCall) []*runner.Result {
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(len(calls))
	done.Add(len(calls))
	results := make([]*runner.Result, len(calls))
	for i, call := range calls {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			results[i] = s.JSON(call.method, call.path, token, call.body)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	return results
}

func readerPublication(t *testing.T, s *cases.Session) {
	checkReaderPublication(t, s, false)
}

func checkReaderPublication(t *testing.T, s *cases.Session, deterministic bool) {
	token := s.Login("owner")
	base, _ := s.RepoPath("target")
	type row struct {
		currentChange
		Sequence int64 `json:"sequence"`
	}
	type feed struct {
		Changes []row `json:"changes"`
		Cursor  int64 `json:"cursor"`
	}
	cursor := int64(0)
	rounds := 8
	if deterministic {
		rounds = 2
	}
	for round := 0; round < rounds; round++ {
		a := newCurrentChange(cases.NewUUID(), "01ARZ3NDEKTSV4RRFFQ69G5FAV")
		b := newCurrentChange(cases.NewUUID(), a.Group)
		if round%2 == 1 {
			b = newCurrentChange(a.Publisher, "01ARZ3NDEKTSV4RRFFQ69G5FAY")
		}
		for _, change := range []currentChange{a, b} {
			s.WantStatusExact(s.JSON("POST", base+"/publisher-registrations", token, map[string]any{"publisher_id": change.Publisher}), 200, "current publisher registration")
		}
		batch := func(c currentChange) any { return map[string]any{"changes": []currentChange{c}} }
		calls := []concurrentCall{
			concurrentCall{"POST", base + "/changes", batch(a)}, concurrentCall{"POST", base + "/changes", batch(a)},
			concurrentCall{"POST", base + "/changes", batch(b)}, concurrentCall{"GET", fmt.Sprintf("%s/changes?after=%d", base, cursor), nil}}
		var results []*runner.Result
		if deterministic {
			results = overlappingCalls(t, s, token, "publish", 0, calls...)
		} else {
			results = concurrentCalls(s, token, calls...)
		}
		for _, res := range results {
			s.WantStatusExact(res, 200, "publication/reader start-barrier attempt")
		}
		var acknowledgements [3]struct {
			Sequences []int64 `json:"sequences"`
		}
		for i := range acknowledgements {
			s.DecodeJSON(results[i], &acknowledgements[i])
		}
		if deterministic {
			s.Assert(results[0].Step, "held-writer-first", []int64{cursor + 1}, acknowledgements[0].Sequences, reflect.DeepEqual(acknowledgements[0].Sequences, []int64{cursor + 1}), "held publication commits before blocked retry/reader/distinct publication")
		}
		seqs := append(append([]int64{}, acknowledgements[0].Sequences...), acknowledgements[2].Sequences...)
		sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
		ok := reflect.DeepEqual(acknowledgements[0].Sequences, acknowledgements[1].Sequences) && reflect.DeepEqual(seqs, []int64{cursor + 1, cursor + 2})
		s.Assert(results[0].Step, "exact-retry-allocation", []int64{cursor + 1, cursor + 2}, acknowledgements, ok, "duplicate publisher/group reuses exact sequence; distinct publisher allocates once")
		var observed feed
		s.DecodeJSON(results[3], &observed)
		remaining := s.JSON("GET", fmt.Sprintf("%s/changes?after=%d", base, observed.Cursor), token, nil)
		s.WantStatusExact(remaining, 200, "continue from observed cursor")
		var tail feed
		s.DecodeJSON(remaining, &tail)
		prefixOK := observed.Cursor == cursor+int64(len(observed.Changes)) && len(observed.Changes) <= 2
		all := append(append([]row{}, observed.Changes...), tail.Changes...)
		expected := map[int64]currentChange{}
		if len(acknowledgements[0].Sequences) == 1 {
			expected[acknowledgements[0].Sequences[0]] = a
		}
		if len(acknowledgements[2].Sequences) == 1 {
			expected[acknowledgements[2].Sequences[0]] = b
		}
		complete := len(all) == 2 && tail.Cursor == cursor+2
		for i, change := range all {
			complete = complete && change.Sequence == cursor+int64(i)+1 && change.currentChange == expected[change.Sequence]
		}
		if deterministic {
			prefixOK = prefixOK && len(observed.Changes) >= 1
		}
		s.Assert(results[3].Step, "committed-prefix", "contiguous committed prefix", observed, prefixOK, "observed reader prefix and continuation must not skip uncommitted allocation")
		s.Assert(remaining.Step, "exact-continuation", "two exact committed sources once", all, complete, "prefix plus continuation matches exact acknowledged publisher/group/source bytes")
		cursor += 2
		empty := s.JSON("GET", fmt.Sprintf("%s/changes?after=%d", base, cursor), token, nil)
		s.WantStatusExact(empty, 200, "terminal feed")
		var end feed
		s.DecodeJSON(empty, &end)
		s.Assert(empty.Step, "terminal-cursor", cursor, end, len(end.Changes) == 0 && end.Cursor == cursor, "retry leaves no later duplicate")
		t.Logf("round %d deterministic=%v same-publisher=%v reader saw %d of 2 new groups", round, deterministic, a.Publisher == b.Publisher, len(observed.Changes))
	}
}

func deletionRaces(t *testing.T, s *cases.Session) {
	checkDeletionRaces(t, s, false)
}

func checkDeletionRaces(t *testing.T, s *cases.Session, deterministic bool) {
	token := s.Login("owner")
	org, _ := s.OrgPath("team")
	sibling, _ := s.RepoPath("sibling")
	before := s.JSON("GET", sibling, token, nil)
	s.WantStatusExact(before, 200, "sibling baseline")
	rounds := 8
	if deterministic {
		rounds = 4
	}
	for round := 0; round < rounds; round++ {
		res := s.JSON("POST", org+"/repos", token, map[string]any{"name": "Race", "slug": fmt.Sprintf("race-%d", round), "creation_key": cases.NewUUID()})
		s.WantStatusExact(res, 201, "disposable race Repo")
		var repo struct {
			ID string `json:"id"`
		}
		s.DecodeJSON(res, &repo)
		if repo.ID == "" {
			t.Fatal("missing race Repo")
		}
		base := org + "/repos/" + repo.ID
		change := newCurrentChange(cases.NewUUID(), "01ARZ3NDEKTSV4RRFFQ69G5FAV")
		s.WantStatusExact(s.JSON("POST", base+"/publisher-registrations", token, map[string]any{"publisher_id": change.Publisher}), 200, "seed publisher")
		registration := map[string]any{"publisher_id": cases.NewUUID()}
		batch := map[string]any{"changes": []currentChange{change}}
		calls := []concurrentCall{{"DELETE", base, nil}, {"DELETE", base, nil}, {"POST", base + "/publisher-registrations", registration}, {"POST", base + "/changes", batch}, {"GET", base + "/deletion", nil}}
		var results []*runner.Result
		if deterministic {
			writer := []int{0, 2, 3, 4}[round]
			mode := []string{"delete", "register", "publish", "preview"}[round]
			results = overlappingCalls(t, s, token, mode, writer, calls...)
			want := 200
			if writer == 0 {
				want = 204
			}
			s.WantStatusExact(results[writer], want, "held operation must finish before queued deletion")
			if writer == 0 {
				for _, result := range results[1:] {
					s.WantStatusExact(result, 404, "delete held first makes every queued operation observe absence")
				}
			}
		} else {
			results = concurrentCalls(s, token, calls...)
		}
		statuses := []int{results[0].Status, results[1].Status}
		sort.Ints(statuses)
		s.Assert(results[0].Step, "single-delete", []int{204, 404}, statuses, reflect.DeepEqual(statuses, []int{204, 404}), "exactly one deletion wins")
		for _, result := range results[2:] {
			s.ExpectStatus(result, 0, cases.StatusIn(200, 404), "operation serializes before deletion or sees absent Repo")
		}
		if results[3].Status == 200 {
			var ack struct {
				Sequences []int64 `json:"sequences"`
			}
			s.DecodeJSON(results[3], &ack)
			s.Assert(results[3].Step, "published-before-delete", []int64{1}, ack.Sequences, reflect.DeepEqual(ack.Sequences, []int64{1}), "successful publication has one committed sequence")
		}
		if results[4].Status == 200 {
			var preview struct {
				Repo struct {
					ID       string `json:"id"`
					Sequence int    `json:"exchange_sequence"`
				} `json:"repo"`
				Changes    int `json:"changes"`
				Publishers int `json:"publisher_registrations"`
				Blobs      int `json:"blobs"`
			}
			s.DecodeJSON(results[4], &preview)
			ok := preview.Repo.ID == repo.ID && preview.Changes >= 0 && preview.Changes <= 1 && preview.Changes == preview.Repo.Sequence && preview.Publishers >= 1 && preview.Publishers <= 2 && preview.Blobs == 0
			if deterministic && round == 3 {
				ok = ok && preview.Changes == 0 && preview.Publishers == 1
			}
			s.Assert(results[4].Step, "consistent-preview", "one internally consistent pre-delete snapshot", preview, ok, "sequence and child counts describe same snapshot")
		}
		// Public absence is shared evidence, not proof of physical orphan cleanup.
		for _, call := range []concurrentCall{{"GET", base, nil}, {"GET", base + "/changes?after=0", nil}, {"GET", base + "/deletion", nil}, {"POST", base + "/publisher-registrations", registration}, {"POST", base + "/changes", batch}} {
			s.WantStatusExact(s.JSON(call.method, call.path, token, call.body), 404, "deleted Repo cannot be accessed or resurrected")
		}
		after := s.JSON("GET", sibling, token, nil)
		s.WantStatusExact(after, 200, "sibling survives")
		var old, current any
		s.DecodeJSON(before, &old)
		s.DecodeJSON(after, &current)
		s.Assert(after.Step, "sibling-preserved", old, current, reflect.DeepEqual(old, current), "deletion leaves unrelated Repo metadata unchanged")
		t.Logf("round %d deterministic=%v statuses delete=%v register=%d publish=%d preview=%d", round, deterministic, statuses, results[2].Status, results[3].Status, results[4].Status)
	}
}
