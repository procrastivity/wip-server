package clientjourneys

import (
	"bytes"
	"crypto/sha256"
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

// The same actual-client scenario runs unchanged against either adapter.
// Publication order varies between independent families, never by illegally
// reversing the causal order inside a family's immutable source history.
func TestClientLifecycleConformance(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			cases.Run(t, cases.Spec{
				ID: fmt.Sprintf("clientjourneys.lifecycle.reverse-%v", reverse), Category: "clientjourneys",
				ProfileRef: "current publisher/source-v2; wip writesurface lifecycle and amendment contract",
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
						res := c.RunIn(c.work, append(args, "--json")...)
						h.wantExit(res, 0, strings.Join(args, " "))
						return res
					}
					setup := func(name, role string) *Client {
						c := h.NewClient(name)
						c.GitClone(c.work, "https://example.invalid/lifecycle/project.git")
						res := run(c, "init")
						h.clientRevisionAssert(res.Step)
						acct := s.Account(role)
						loginClient(h, c, acct.Email, s.Password(role), acct.UserID)
						run(c, "plumbing", "sync", "pair", "--org", s.Manifest.Orgs["team"].ID, "--server-repo", s.Manifest.Repos["target"].ID)
						return c
					}
					a, b := setup("a", "owner"), setup("b", "member")
					birth := func(c *Client, kind, parent, title string) string {
						args := []string{"plumbing", kind, "create"}
						if parent != "" {
							args = append(args, parent)
						}
						args = append(args, "--title", title)
						if kind == "matter" {
							args = append(args, "--locator", strings.ToLower(title))
						}
						res := run(c, args...)
						var node struct {
							ID string `json:"id"`
						}
						if err := json.Unmarshal([]byte(res.Stdout), &node); err != nil || node.ID == "" {
							t.Fatalf("birth: %s (%v)", res.Stdout, err)
						}
						return node.ID
					}
					type expectedNode struct {
						id, kind, parent, title, state string
						removed                        bool
					}
					var expected []expectedNode
					type prose struct {
						id, kind string
						bytes    []byte
					}
					var contents []prose
					var orders [][]string
					for i, c := range []*Client{a, b} {
						label := []string{"Alpha", "Beta"}[i]
						matter := birth(c, "matter", "", label)
						stage := birth(c, "stage", matter, label+" phase")
						x := birth(c, "step", stage, label+" finish")
						y := birth(c, "step", stage, label+" cancel")
						z := birth(c, "step", stage, label+" remove")
						run(c, "plumbing", "step", "reorder", stage, y, z, x)
						run(c, "plumbing", "step", "remove", z, "--reason", "deliberate descoping")
						for _, verb := range []string{"start", "pause", "resume", "finish"} {
							run(c, "plumbing", verb, x)
						}
						run(c, "plumbing", "start", y)
						run(c, "plumbing", "cancel", y)
						run(c, "plumbing", "pause", stage)
						expected = append(expected, expectedNode{matter, "matter", "", label, "in-progress", false}, expectedNode{stage, "stage", matter, label + " phase", "paused", false}, expectedNode{x, "step", stage, label + " finish", "done", false}, expectedNode{y, "step", stage, label + " cancel", "canceled", false}, expectedNode{z, "step", stage, label + " remove", "planned", true})
						orders = append(orders, []string{y, x})
						brief := []byte(label + " inline résumé — λ\nnonidentical ending " + fmt.Sprint(i) + "\n")
						body := []byte(strings.Repeat(label+" spilled bytes :: λ\n", 50000) + "unique tail " + fmt.Sprint(i))
						for _, p := range []prose{{matter, "brief", brief}, {x, "body", body}} {
							file := filepath.Join(c.Root(), p.kind+".txt")
							if err := os.WriteFile(file, p.bytes, 0600); err != nil {
								t.Fatal(err)
							}
							run(c, "plumbing", p.kind, p.id, "--file", file)
							contents = append(contents, p)
						}
					}
					first, second := a, b
					if reverse {
						first, second = b, a
					}
					// A committed-but-lost source acknowledgement must replay exactly.
					h.proxy.DropResponse("lifecycle lost source ack", func(method, path string) bool { return method == "POST" && strings.HasSuffix(path, "/changes") }, 1)
					lost := first.RunIn(first.work, "plumbing", "sync", "run", "--json")
					h.wantExitNonZero(lost, "lost source acknowledgement")
					var dropped []wireCall
					for _, call := range lost.Wire {
						if call.Dropped {
							dropped = append(dropped, call)
						}
					}
					if len(dropped) != 1 || dropped[0].Status != 200 {
						t.Fatalf("expected one committed successful dropped changes response: %+v", dropped)
					}
					retry := run(first, "plumbing", "sync", "run")
					identical := false
					for _, call := range retry.Wire {
						if call.Method == "POST" && strings.HasSuffix(wirePath(call), "/changes") && call.Status == 200 && bytes.Equal(call.ReqBody, dropped[0].ReqBody) && bytes.Equal(call.RespBody, dropped[0].RespBody) {
							identical = true
						}
					}
					h.assert(retry.Step, "exact-lost-ack-replay", true, identical, identical, "successful immutable request replay receives the same committed acknowledgement")
					run(second, "plumbing", "sync", "run")
					for _, c := range []*Client{first, second, first, second} {
						run(c, "plumbing", "sync", "run", "--all")
					}
					check := func(c *Client) {
						res := run(c, "plumbing", "sync", "status")
						var status struct {
							Categories struct{ Waiting, Conflicts, Queued int }
						}
						if err := json.Unmarshal([]byte(res.Stdout), &status); err != nil {
							t.Fatal(err)
						}
						h.assert(res.Step, "settled", 0, status.Categories, status.Categories.Waiting == 0 && status.Categories.Conflicts == 0 && status.Categories.Queued == 0, "all immutable histories integrated without conflicts or queued work")
						nodes := c.storeQuery(t, `SELECT id,kind,parent,title,lifecycle,tombstone_event FROM nodes ORDER BY id`)
						h.assert(res.Step, "family-count", len(expected), len(nodes), len(nodes) == len(expected), "no missing or merged family identities")
						for _, want := range expected {
							var got map[string]any
							for _, n := range nodes {
								if str(n["id"]) == want.id {
									got = n
									break
								}
							}
							ok := got != nil && str(got["kind"]) == want.kind && str(got["parent"]) == want.parent && str(got["title"]) == want.title && str(got["lifecycle"]) == want.state && (str(got["tombstone_event"]) != "") == want.removed
							h.assert(res.Step, "family-state", map[string]any{"id": want.id, "kind": want.kind, "parent": want.parent, "title": want.title, "lifecycle": want.state, "removed": want.removed}, got, ok, "explicit expected identity, parent, title, lifecycle and tombstone")
						}
						for _, order := range orders {
							rows := c.storeQuery(t, fmt.Sprintf(`SELECT id FROM nodes WHERE parent=(SELECT parent FROM nodes WHERE id='%s') AND tombstone_event IS NULL ORDER BY sort_key`, order[0]))
							var ids []string
							for _, row := range rows {
								ids = append(ids, str(row["id"]))
							}
							h.assert(res.Step, "amended-order", order, ids, reflect.DeepEqual(order, ids), "reorder and remove retain the intended live sibling order")
						}
						for _, p := range contents {
							rows := c.storeQuery(t, fmt.Sprintf(`SELECT hex(bytes) AS bytes,blob_ref,sha256,byte_len FROM content WHERE node='%s' AND kind='%s' ORDER BY id`, p.id, p.kind))
							if len(rows) != 1 {
								t.Fatalf("content %s/%s: %v", p.id, p.kind, rows)
							}
							row := rows[0]
							var raw []byte
							if ref := str(row["blob_ref"]); ref != "" {
								var err error
								raw, err = os.ReadFile(filepath.Join(c.blobDir(t), ref))
								if err != nil {
									t.Fatal(err)
								}
							} else {
								var err error
								raw, err = hex.DecodeString(str(row["bytes"]))
								if err != nil {
									t.Fatal(err)
								}
							}
							h.assert(res.Step, "exact-content", fmt.Sprintf("%x", sha256.Sum256(p.bytes)), fmt.Sprintf("%x", sha256.Sum256(raw)), string(raw) == string(p.bytes) && num(row["byte_len"]) == float64(len(p.bytes)), "independently expected inline/spilled bytes and length")
						}
					}
					check(a)
					check(b)
					// A later round is authored on the OTHER client's received
					// family. Neither backend can pass by merely returning each
					// writer's own initial history. Reverse the publication order
					// again and check the explicitly changed final state.
					for i, c := range []*Client{b, a} {
						stage := &expected[i*5+1]
						run(c, "plumbing", "resume", stage.id)
						stage.state = "in-progress"
						leaf := birth(c, "step", stage.id, []string{"Alpha later", "Beta later"}[i])
						run(c, "plumbing", "start", leaf)
						run(c, "plumbing", "pause", leaf)
						expected = append(expected, expectedNode{leaf, "step", stage.id, []string{"Alpha later", "Beta later"}[i], "paused", false})
						orders[i] = append(orders[i], leaf)
					}
					for _, c := range []*Client{second, first, second, first} {
						run(c, "plumbing", "sync", "run", "--all")
					}
					check(a)
					check(b)
					// A third genuinely empty store reconstructs the completed histories,
					// including amendments, terminal states and spilled dependencies.
					third := setup("fresh-reconstruction", "member")
					if got := third.nodeLocators(t); len(got) != 0 {
						t.Fatalf("third store was not empty: %v", got)
					}
					run(third, "plumbing", "sync", "run", "--all")
					check(third)
					for _, c := range []*Client{a, b, third} {
						before := c.storeQuery(t, `SELECT id,type,payload FROM events ORDER BY id`)
						res := run(c, "plumbing", "sync", "run", "--all")
						after := c.storeQuery(t, `SELECT id,type,payload FROM events ORDER BY id`)
						h.assert(res.Step, "inert-replay", len(before), len(after), reflect.DeepEqual(before, after), "reopened actual client retry appends no effects")
					}
					// Compare the public v2 feed to the exact immutable exports
					// the real clients retained, not to a reconstructed JSON source.
					verification := run(third, "plumbing", "sync", "status")
					exports := a.exportGroups(t)
					for id, raw := range b.exportGroups(t) {
						if _, duplicate := exports[id]; duplicate {
							t.Fatalf("duplicate independently authored group %s", id)
						}
						exports[id] = raw
					}
					path, err := s.RepoPath("target")
					if err != nil {
						t.Fatal(err)
					}
					token := a.ReadCredentials(t)["default"].Token
					cursor := int64(0)
					seen := map[string]bool{}
					type identity struct {
						Publisher  string `json:"publisher_id"`
						Group      string `json:"group_id"`
						SourceRepo string `json:"source_repo_id"`
						Source     string `json:"source"`
					}
					feed := map[int64]identity{}
					for {
						res := s.JSON("GET", fmt.Sprintf("%s/changes?after=%d", path, cursor), token, nil)
						s.WantStatusClass(res, 200, "2xx")
						var page struct {
							Changes []struct {
								Version    int    `json:"version"`
								Sequence   int64  `json:"sequence"`
								Publisher  string `json:"publisher_id"`
								Group      string `json:"group_id"`
								SourceRepo string `json:"source_repo_id"`
								Source     string `json:"source"`
							} `json:"changes"`
							Cursor int64 `json:"cursor"`
						}
						s.DecodeJSON(res, &page)
						if len(page.Changes) == 0 {
							h.assert(verification.Step, "terminal-cursor", cursor, page.Cursor, page.Cursor == cursor, "empty terminal feed retains its cursor")
							break
						}
						for _, change := range page.Changes {
							var original struct {
								Publisher  string `json:"publisher_id"`
								Group      string `json:"group_id"`
								SourceRepo string `json:"source_repo_id"`
								Source     string `json:"source"`
							}
							if err := json.Unmarshal([]byte(exports[change.Group]), &original); err != nil {
								t.Fatalf("unexpected feed group %s: %v", change.Group, err)
							}
							ok := change.Version == 2 && change.Sequence == cursor+1 && !seen[change.Group] && change.Publisher == original.Publisher && change.SourceRepo == original.SourceRepo && change.Source == original.Source
							h.assert(verification.Step, "immutable-v2-feed", original, change, ok, "contiguous exactly-once feed preserves publisher, group, source Repo and verbatim source")
							if !ok {
								t.Fatal("feed identity/order/source mismatch")
							}
							cursor = change.Sequence
							seen[change.Group] = true
							feed[cursor] = identity{change.Publisher, change.Group, change.SourceRepo, change.Source}
						}
						if page.Cursor != cursor {
							t.Fatal("feed cursor mismatch")
						}
					}
					h.assert(verification.Step, "complete-feed", len(exports), len(seen), len(exports) == len(seen), "lost acknowledgement neither duplicates nor omits original groups")
					for _, c := range []*Client{a, b, third} {
						inbox := c.inbox(t)
						h.assert(verification.Step, "reconstruction-receipts", len(seen), len(inbox), len(seen) == len(inbox), "each independent store durably received the complete feed")
						for _, row := range inbox {
							var envelope identity
							if err := json.Unmarshal([]byte(row.Envelope), &envelope); err != nil {
								t.Fatal(err)
							}
							original, exists := feed[row.Sequence]
							h.assert(verification.Step, "verbatim-receipt", original, envelope, exists && original == envelope && row.Applied == 1, "each feed sequence retains its exact publisher/group/source Repo/source and is applied")
						}
					}
				},
			})
		})
	}
}
