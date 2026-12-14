package clientjourneys

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// BDS-306: expectations are documented in Wip's
// docs/concurrent-edit-qualification.md before these assertions. Reverse only
// independent publication, never causal history. Local accepted conflicts need
// not converge with each other or with a fresh store's first-published history.
func TestClientConcurrentAmendmentConformance(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			cases.Run(t, cases.Spec{
				ID: fmt.Sprintf("clientjourneys.amendment.reverse-%v", reverse), Category: "clientjourneys",
				ProfileRef: "current source-v2; wip BDS-306 concurrent-edit qualification",
				Requires:   []string{"provision"},
				Scenario: runner.ScenarioSpec{
					Accounts: []runner.AccountSpec{{Role: "owner"}, {Role: "member"}},
					Orgs:     []runner.OrgSpec{{Ref: "team", Kind: "shared", Members: []runner.OrgMemberSpec{{Account: "owner", Role: "owner"}, {Account: "member", Role: "member"}}}},
					Repos:    []runner.RepoSpec{{Ref: "target", Org: "team"}},
				},
				Run: func(t *testing.T, s *cases.Session) {
					h := newHarness(t, s, "")
					defer h.finish()
					run := func(c *Client, args ...string) *ExecResult {
						r := c.RunIn(c.work, append(args, "--json")...)
						h.wantExit(r, 0, strings.Join(args, " "))
						return r
					}
					setup := func(name, role string) *Client {
						c := h.NewClient(name)
						c.GitClone(c.work, "https://example.invalid/amendments/project.git")
						r := run(c, "init")
						h.clientRevisionAssert(r.Step)
						acct := s.Account(role)
						loginClient(h, c, acct.Email, s.Password(role), acct.UserID)
						run(c, "plumbing", "sync", "pair", "--org", s.Manifest.Orgs["team"].ID, "--server-repo", s.Manifest.Repos["target"].ID)
						return c
					}
					idFrom := func(r *ExecResult) string {
						var n struct{ ID string }
						if err := json.Unmarshal([]byte(r.Stdout), &n); err != nil || n.ID == "" {
							t.Fatalf("node: %s (%v)", r.Stdout, err)
						}
						return n.ID
					}
					syncAll := func(clients ...*Client) {
						for _, c := range clients {
							run(c, "plumbing", "sync", "run", "--all")
						}
					}
					a, b := setup("a", "owner"), setup("b", "member")
					matter := idFrom(run(a, "plumbing", "matter", "create", "--title", "Shared", "--locator", "shared"))
					appendable := idFrom(run(a, "plumbing", "matter", "create", "--title", "Appendable", "--locator", "appendable"))
					sequential := idFrom(run(a, "plumbing", "step", "create", matter, "--title", "Sequential"))
					competing := idFrom(run(a, "plumbing", "step", "create", matter, "--title", "Competing"))
					syncAll(a, b)
					// Observed, sequential cross-publisher amendment: B removes the
					// replacement only after receiving A's accepted replacement.
					replacement := idFrom(run(a, "plumbing", "step", "replace", sequential, "--title", "Sequential replacement"))
					syncAll(a, b)
					run(b, "plumbing", "step", "remove", replacement, "--reason", "observed replacement")
					syncAll(b, a)

					// Both writers act before either receives the other history.
					rivalReplacement := idFrom(run(a, "plumbing", "step", "replace", competing, "--title", "A replacement"))
					run(b, "plumbing", "step", "remove", competing, "--reason", "B independent removal")
					plans := []string{"A plan: résumé λ\nunique alpha tail\n", "B plan: different β\nunique bravo tail\n"}
					findings := []string{"A finding after A plan λ\n", "B finding after B plan β with longer tail\n"}
					independent := []string{"A independent observation λ\n", "B independent observation β and unique tail\n"}
					var roots []string
					for i, c := range []*Client{a, b} {
						for _, prose := range []struct{ kind, body string }{{"workplan", plans[i]}, {"finding", findings[i]}} {
							file := filepath.Join(c.Root(), prose.kind+".txt")
							if err := os.WriteFile(file, []byte(prose.body), 0600); err != nil {
								t.Fatal(err)
							}
							args := []string{"plumbing", prose.kind}
							if prose.kind == "finding" {
								args = append(args, "add")
							}
							run(c, append(args, matter, "--file", file)...)
						}
						// This other subject still has the accepted common baseline;
						// neither append depends on a competing workplan.
						run(c, "plumbing", "finding", "add", appendable, independent[i])
						roots = append(roots, idFrom(run(c, "plumbing", "matter", "create", "--title", []string{"A root", "B root"}[i], "--locator", "occupied")))
					}
					// Sequential duplicate refusal must commit no new event.
					before := a.storeQuery(t, `SELECT id FROM events ORDER BY id`)
					duplicate := a.RunIn(a.work, "plumbing", "matter", "create", "--title", "Duplicate", "--locator", "occupied", "--json")
					h.wantExitNonZero(duplicate, "sequential duplicate locator")
					h.assert(duplicate.Step, "locator-refusal", "validation.locator-collision", duplicate.Stdout+duplicate.Stderr, strings.Contains(duplicate.Stdout+duplicate.Stderr, "validation.locator-collision"), "ordinary sequential duplicate is rejected")
					h.assert(duplicate.Step, "no-duplicate-commit", before, a.storeQuery(t, `SELECT id FROM events ORDER BY id`), reflect.DeepEqual(before, a.storeQuery(t, `SELECT id FROM events ORDER BY id`)), "refused command appends no event")
					first, second := a, b
					if reverse {
						first, second = b, a
					}
					syncAll(first, second, first, second)
					third := setup("fresh", "member")
					if len(third.nodeLocators(t)) != 0 {
						t.Fatal("reconstruction store was not empty")
					}
					syncAll(third)

					check := func(c *Client, acceptsA bool) {
						res := run(c, "plumbing", "sync", "status")
						var status struct {
							Categories struct{ Waiting, Conflicts, Queued int }
						}
						if err := json.Unmarshal([]byte(res.Stdout), &status); err != nil {
							t.Fatal(err)
						}
						h.assert(res.Step, "retained-conflicts", "3 conflicts; 1 waiting; 0 queued", status.Categories, status.Categories.Conflicts == 3 && status.Categories.Waiting == 1 && status.Categories.Queued == 0, "independent amendment, workplan and root locator conflict; finding after the rejected plan waits")
						wantNode := func(id, title, locator string, removed bool) {
							rows := c.storeQuery(t, fmt.Sprintf(`SELECT title,locator,lifecycle,tombstone_event FROM nodes WHERE id='%s'`, id))
							ok := len(rows) == 1 && str(rows[0]["title"]) == title && str(rows[0]["locator"]) == locator && str(rows[0]["lifecycle"]) == "planned" && (str(rows[0]["tombstone_event"]) != "") == removed
							h.assert(res.Step, "explicit-node", []any{id, title, locator, "planned", removed}, rows, ok, "expected identity, content, address, state and tombstone")
						}
						wantNode(sequential, "Sequential", "step-01", true)
						wantNode(competing, "Competing", "step-02", true)
						wantNode(replacement, "Sequential replacement", "step-03", true)
						wantNode(appendable, "Appendable", "appendable", false)
						idx := 1
						if acceptsA {
							idx = 0
							wantNode(rivalReplacement, "A replacement", "step-04", false)
						} else {
							rows := c.storeQuery(t, fmt.Sprintf(`SELECT id FROM nodes WHERE id='%s'`, rivalReplacement))
							h.assert(res.Step, "no-partial-replacement", 0, len(rows), len(rows) == 0, "conflicted replacement births no identity")
						}
						wantNode(roots[idx], []string{"A root", "B root"}[idx], "occupied", false)
						rows := c.storeQuery(t, fmt.Sprintf(`SELECT id FROM nodes WHERE id='%s'`, roots[1-idx]))
						h.assert(res.Step, "no-root-merge", 0, len(rows), len(rows) == 0, "conflicting root identity is not projected")
						content := c.storeQuery(t, fmt.Sprintf(`SELECT kind,hex(bytes) AS bytes FROM content WHERE node='%s' ORDER BY kind,id`, matter))
						got := map[string]int{}
						for _, row := range content {
							body, err := hex.DecodeString(str(row["bytes"]))
							if err != nil {
								t.Fatal(err)
							}
							got[str(row["kind"])+":"+string(body)]++
						}
						want := map[string]int{"workplan:" + plans[idx]: 1, "findings:" + findings[idx]: 1}
						h.assert(res.Step, "exact-content", want, got, reflect.DeepEqual(want, got), "accepted plan and dependent finding retain exact bytes; rejected predecessor does not become an independent append")
						rows = c.storeQuery(t, fmt.Sprintf(`SELECT hex(bytes) AS bytes FROM content WHERE node='%s' AND kind='findings' ORDER BY id`, appendable))
						appends := map[string]int{}
						for _, row := range rows {
							body, err := hex.DecodeString(str(row["bytes"]))
							if err != nil {
								t.Fatal(err)
							}
							appends[string(body)]++
						}
						wantAppends := map[string]int{independent[0]: 1, independent[1]: 1}
						h.assert(res.Step, "independent-appends", wantAppends, appends, reflect.DeepEqual(wantAppends, appends), "both same-baseline findings integrate once with distinct exact bytes")
					}
					check(a, true)
					check(b, false)
					check(third, !reverse)

					// Reopened CLI retries must preserve both effects and retained
					// decisions, not merely their counts. No re-export of imports.
					for _, c := range []*Client{a, b, third} {
						query := `SELECT id,type,payload FROM events ORDER BY id`
						events := c.storeQuery(t, query)
						decisions := c.storeQuery(t, `SELECT id,source,decision FROM experiment_sources ORDER BY id`)
						exports := c.exportGroups(t)
						syncAll(c)
						res := run(c, "plumbing", "sync", "status")
						h.assert(res.Step, "inert-replay", events, c.storeQuery(t, query), reflect.DeepEqual(events, c.storeQuery(t, query)), "retry appends no effects")
						h.assert(res.Step, "stable-decisions", decisions, c.storeQuery(t, `SELECT id,source,decision FROM experiment_sources ORDER BY id`), reflect.DeepEqual(decisions, c.storeQuery(t, `SELECT id,source,decision FROM experiment_sources ORDER BY id`)), "retry preserves exact accepted/conflicted source decisions")
						h.assert(res.Step, "stable-exports", exports, c.exportGroups(t), reflect.DeepEqual(exports, c.exportGroups(t)), "imports never become duplicate originals")
					}
					// Compare backend feed and every durable receipt against actual
					// immutable client exports, including the conflicted sources.
					type identity struct {
						Publisher string `json:"publisher_id"`
						Group     string `json:"group_id"`
						Repo      string `json:"source_repo_id"`
						Source    string `json:"source"`
					}
					originals := map[string]identity{}
					for _, c := range []*Client{a, b} {
						for group, raw := range c.exportGroups(t) {
							var original identity
							if err := json.Unmarshal([]byte(raw), &original); err != nil {
								t.Fatal(err)
							}
							if _, exists := originals[group]; exists {
								t.Fatal("duplicate original", group)
							}
							originals[group] = original
						}
					}
					if len(third.exportGroups(t)) != 0 {
						t.Fatal("fresh receiver re-exported imported history")
					}
					path, err := s.RepoPath("target")
					if err != nil {
						t.Fatal(err)
					}
					token := a.ReadCredentials(t)["default"].Token
					feed := map[int64]identity{}
					seen := map[string]bool{}
					cursor := int64(0)
					for {
						res := s.JSON("GET", fmt.Sprintf("%s/changes?after=%d", path, cursor), token, nil)
						s.WantStatusClass(res, 200, "2xx")
						var page struct {
							Changes []struct {
								identity
								Sequence int64 `json:"sequence"`
								Version  int   `json:"version"`
							} `json:"changes"`
							Cursor int64 `json:"cursor"`
						}
						s.DecodeJSON(res, &page)
						for _, change := range page.Changes {
							if change.Version != 2 || change.Sequence != cursor+1 || seen[change.Group] || originals[change.Group] != change.identity {
								t.Fatal("feed changed original identity/source or duplicated history", change.Group)
							}
							seen[change.Group] = true
							cursor = change.Sequence
							feed[cursor] = change.identity
						}
						if page.Cursor != cursor {
							t.Fatal("incorrect cursor")
						}
						if len(page.Changes) == 0 {
							break
						}
					}
					if len(feed) != len(originals) {
						t.Fatal("feed omitted originals")
					}
					for _, c := range []*Client{a, b, third} {
						inbox := c.inbox(t)
						if len(inbox) != len(feed) {
							t.Fatal("missing receipts", c.name)
						}
						for _, row := range inbox {
							var got identity
							if err := json.Unmarshal([]byte(row.Envelope), &got); err != nil {
								t.Fatal(err)
							}
							if got != feed[row.Sequence] || row.Applied != 1 {
								t.Fatal("receipt lost exact source evidence", c.name, row.Sequence)
							}
						}
					}
				},
			})
		})
	}
}
