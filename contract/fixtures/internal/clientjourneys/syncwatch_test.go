// Step-08 of the wip-server-contract matter: two-client sync/watch
// journeys against the disposable Cloud baseline
// (contract/inventory/wip-client-journeys.md; profile §4 feed/blobs,
// §5.1–§5.3 fidelity, §11.6 origin revocation).
//
// What these cases prove that step-07 could not:
//
//   - TWO unchanged wip client binaries, each with its own isolated
//     HOME/XDG roots and its own cloned store, pair to the SAME server
//     repo and exchange through the fault proxy — one uploads real work
//     (a matter birth plus a >1 MiB spilled Brief), the other receives
//     the identical feed envelopes byte-for-byte, fetches the spilled
//     blob, and materializes the same node identity locally;
//   - asymmetric history: a late-joining client obtains the FULL feed
//     history (adapter-seeded rows plus rows uploaded after the first
//     client synced), and both clients' durable inboxes are identical;
//   - denied access: membership revocation refuses the member's sync
//     (404, non-member is not-found per RepoPolicy/OrganizationPolicy)
//     while the owner's reads continue; origin revocation refuses that
//     origin's re-registration (403) while feed reads continue; both
//     restore paths return the client to green;
//   - `sync watch --all` polls the live feed: a change uploaded while
//     the watcher runs is received on a later cycle, observed through
//     the NDJSON cycle records and the durable inbox.
//
// Evidence: client EXEC steps + proxied wire exchanges land in
// <case>.client.json; Session API verification legs land in
// <case>.json. Bearer tokens, passwords and cookie values are
// auto-registered/redacted by the recorder (§5.4); blob bodies are
// deterministic generator bytes, never credentials.
package clientjourneys

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// ---------------------------------------------------------------------------
// Shared step-08 helpers
// ---------------------------------------------------------------------------

// sharedOrgScenario is the two-account shared-org baseline every step-08
// case provisions (profile §11.9 member allowances need a real member).
func sharedOrgScenario(repoSlug string) runner.ScenarioSpec {
	return runner.ScenarioSpec{
		Accounts: []runner.AccountSpec{{Role: "owner"}, {Role: "member"}},
		Orgs: []runner.OrgSpec{{
			Ref:  "team",
			Kind: "shared",
			Members: []runner.OrgMemberSpec{
				{Account: "owner", Role: "owner"},
				{Account: "member", Role: "member"},
			},
		}},
		Repos: []runner.RepoSpec{{Ref: "target", Org: "team", Slug: repoSlug}},
	}
}

// pairedClient drives one identity through the real onboarding path:
// `wip init` in a fresh clone (local attach, zero network), `sync login`
// with --password-file, then `sync pair --org/--server-repo` against the
// provisioned shared repo. Returns the client, its clone dir, the
// client-held bearer token (registered as a secret by loginClient), and
// the pair invocation's ExecResult (its Step anchors later asserts).
func pairedClient(h *Harness, name, email, password string, userID int64, orgID, repoID string) (*Client, string, string, *ExecResult) {
	h.t.Helper()
	c := h.NewClient(name)
	clone := c.Mkdir("clone")
	c.GitClone(clone, "https://git.example.test/team/shared.git")

	res := c.RunIn(clone, "init")
	h.wantExit(res, 0, name+": wip init attaches clone+worktree (onboarding off)")
	assertClientStore(h, c, res.Step)

	token := loginClient(h, c, email, password, userID)

	res = c.RunIn(clone, "plumbing", "sync", "pair", "--org", orgID, "--server-repo", repoID)
	h.wantExit(res, 0, name+": sync pair binds the clone to the shared server repo")
	meCalls := wireCalls(res.Wire, "GET", "/api/me")
	if len(meCalls) == 1 {
		h.wantExact(meCalls[0], 200, name+": pair account identify")
	}
	return c, clone, token, res
}

// downloadAllChanges pages the repo feed to exhaustion through the
// Session API, asserting status + §4 contiguity on every page.
func downloadAllChanges(t *testing.T, s *cases.Session, token, repoRef string) []cases.FeedChange {
	t.Helper()
	var all []cases.FeedChange
	var after int64
	for {
		page := s.DownloadChanges(token, repoRef, after)
		s.WantStatusClass(page.Result, 200, "2xx")
		s.AssertFeedContiguous(page)
		all = append(all, page.Changes...)
		if len(page.Changes) == 0 {
			return all
		}
		after = page.Cursor
	}
}

// storedExchangeChange mirrors the client's marshaled exchange_inbox
// envelope — the ExchangeChange JSON shape (lowercase wire keys) the
// store retains verbatim for re-import.
type storedExchangeChange struct {
	Version        int    `json:"version"`
	InstallationID string `json:"installation_id"`
	GroupID        string `json:"group_id"`
	SourceRepoID   string `json:"source_repo_id"`
	Source         string `json:"source"`
	Sequence       int64  `json:"sequence"`
	UploaderID     int64  `json:"uploader_id"`
	ReceivedAt     string `json:"received_at"`
}

// feedMatchesChange reports whether a retained inbox envelope carries
// exactly the feed row's fields — the "intended source facts" check:
// sequence, identities, source bytes, uploader and receipt time all
// survive the round trip unchanged.
func feedMatchesChange(env string, f cases.FeedChange) bool {
	var c storedExchangeChange
	if err := json.Unmarshal([]byte(env), &c); err != nil {
		return false
	}
	return c.Version == f.Version &&
		c.InstallationID == f.InstallationID &&
		c.GroupID == f.GroupID &&
		c.SourceRepoID == f.SourceRepoID &&
		c.Source == f.Source &&
		c.Sequence == f.Sequence &&
		c.UploaderID == f.UploaderID &&
		c.ReceivedAt == f.ReceivedAt
}

// assertInboxMatchesFeed verifies the client's durable inbox is exactly
// the server feed: same row count, contiguous sequences matching the
// feed's, every envelope applied, and every envelope field-identical to
// the corresponding feed row. Returns the inbox rows for reuse.
func assertInboxMatchesFeed(h *Harness, step int, c *Client, feed []cases.FeedChange) []inboxRow {
	h.t.Helper()
	inbox := c.inbox(h.t)
	ok := len(inbox) == len(feed)
	var firstBad string
	for i := 0; i < len(inbox) && i < len(feed); i++ {
		if inbox[i].Sequence != feed[i].Sequence || inbox[i].Applied != 1 || !feedMatchesChange(inbox[i].Envelope, feed[i]) {
			ok = false
			if firstBad == "" {
				firstBad = fmt.Sprintf("seq %d", inbox[i].Sequence)
			}
		}
	}
	h.assert(step, "inbox-feed-equality",
		map[string]any{"rows": len(feed), "sequences": "feed order", "envelopes": "field-identical"},
		map[string]any{"rows": len(inbox), "first_bad": firstBad},
		ok, "client inbox is exactly the server feed — no missing, reordered or retargeted rows")
	return inbox
}

// assertInboxIdentical verifies two clients retained byte-identical
// inbox envelopes for every sequence — the two-client convergence
// assertion at the durable-evidence layer.
func assertInboxIdentical(h *Harness, step int, a, b *Client) {
	h.t.Helper()
	ai, bi := a.inbox(h.t), b.inbox(h.t)
	ok := len(ai) == len(bi)
	var firstBad string
	for i := 0; i < len(ai) && i < len(bi); i++ {
		if ai[i].Sequence != bi[i].Sequence || ai[i].Envelope != bi[i].Envelope {
			ok = false
			if firstBad == "" {
				firstBad = fmt.Sprintf("seq %d", ai[i].Sequence)
			}
		}
	}
	h.assert(step, "two-client-inbox-equality",
		map[string]any{"rows": len(ai), "envelopes": "byte-identical"},
		map[string]any{"rows_b": len(bi), "first_bad": firstBad},
		ok, "both clients retained identical inbox envelopes for the full history")
}

// assertCursor verifies the client's feed cursor equals want.
func assertCursor(h *Harness, step int, c *Client, want int64) {
	h.t.Helper()
	bindings := c.bindingCursor(h.t)
	got := ""
	if len(bindings) == 1 {
		got = fmt.Sprint(num(bindings[0]["cursor"]))
	}
	h.assert(step, "feed-cursor", fmt.Sprint(want), got,
		len(bindings) == 1 && got == fmt.Sprint(want),
		"exchange_bindings cursor advanced exactly to the last received sequence")
}

// sourceEventTypes extracts the portable event types a feed page carries.
func sourceEventTypes(feed []cases.FeedChange) []string {
	out := make([]string, 0, len(feed))
	for _, f := range feed {
		var src struct {
			Actions []struct {
				Event struct {
					Type string `json:"Type"`
				} `json:"Event"`
			} `json:"Actions"`
		}
		if json.Unmarshal([]byte(f.Source), &src) == nil && len(src.Actions) > 0 {
			out = append(out, src.Actions[0].Event.Type)
		} else {
			out = append(out, "<unparseable>")
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Case 1: two-client convergence — real uploads, spilled blob, byte-equal
// inboxes, materialized identity on the receiver.
// ---------------------------------------------------------------------------

func TestClientSyncTwoClientConvergence(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "clientjourneys.sync.two-client-convergence",
		Category:   "clientjourneys",
		ProfileRef: "public-profile.md §4 exchange feed/blobs, §5.1–§5.3 source+byte fidelity, §11.6 origins; client §5 sync run; inventory step-08",
		Scenario:   sharedOrgScenario("conf-cj-sync-target"),
		Run: func(t *testing.T, s *cases.Session) {
			h := newHarness(t, s, "")
			defer h.finish()

			orgID := s.Manifest.Orgs["team"].ID
			repoID := s.Manifest.Repos["target"].ID
			repoPath, err := s.RepoPath("target")
			if err != nil {
				t.Fatalf("clientjourneys %s: repo path: %v", s.ID, err)
			}
			ownerAcct := s.Account("owner")
			memberAcct := s.Account("member")

			// ---- Both identities onboard independently against the SAME
			// server repo: separate sandboxes, separate cloned stores,
			// separate installation_ids.
			cA, cloneA, _, _ := pairedClient(h, "owner", ownerAcct.Email, s.Password("owner"), ownerAcct.UserID, orgID, repoID)
			cB, cloneB, _, pairB := pairedClient(h, "member", memberAcct.Email, s.Password("member"), memberAcct.UserID, orgID, repoID)

			instA := cA.installationID(h.t)
			instB := cB.installationID(h.t)
			h.assert(pairB.Step, "distinct-installations", "two different installation_ids",
				map[string]any{"a": instA, "b": instB},
				instA != "" && instB != "" && instA != instB,
				"each client registered its own installation origin")

			// ---- Client A produces real portable work: a matter birth,
			// then a Brief larger than the 1 MiB spill threshold so its
			// bytes travel as a content-addressed blob (profile §4).
			res := cA.RunIn(cloneA, "plumbing", "matter", "create",
				"--title", "Conformance Sync Matter", "--locator", "conf-sync-matter", "--json")
			h.wantExit(res, 0, "owner: matter create (portable birth)")
			var birth struct {
				ID      string `json:"id"`
				Locator string `json:"locator"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &birth); err != nil || birth.ID == "" {
				h.t.Fatalf("clientjourneys %s: parse matter create output: %v\n%s", s.ID, err, res.Stdout)
			}

			briefBytes := s.Gen("sha256-chain:1179648") // 1.125 MiB > SpillThreshold
			briefDir := cA.Mkdir("payloads")
			briefPath := filepath.Join(briefDir, "brief.bin")
			if err := os.WriteFile(briefPath, briefBytes, 0o600); err != nil {
				t.Fatalf("clientjourneys %s: write brief payload: %v", s.ID, err)
			}
			res = cA.RunIn(cloneA, "plumbing", "brief", "conf-sync-matter", "--file", briefPath, "--json")
			h.wantExit(res, 0, "owner: brief write >1MiB (spills to blob)")

			// ---- A's one explicit exchange pass: idempotent origin
			// re-register, blob PUT before the changes POST, feed pull.
			res = cA.RunIn(cloneA, "plumbing", "sync", "run")
			h.wantExit(res, 0, "owner: sync run uploads work + pulls feed")

			originPosts := wireCalls(res.Wire, "POST", repoPath+"/origins")
			if len(originPosts) >= 1 {
				h.wantExact(originPosts[0], 200, "owner run: POST /origins (baseline 200)")
			}
			blobPuts := wireCallsPrefix(res.Wire, "PUT", repoPath+"/blobs/")
			h.assert(res.Step, "blob-upload", ">=1 PUT /blobs/{digest}", len(blobPuts), len(blobPuts) >= 1,
				"spilled brief bytes uploaded as a content-addressed blob before the change")
			for _, call := range blobPuts {
				h.wantStatus(call, 201, cases.StatusIn(200, 201), "200|201", "blob store (baseline 201 on create)")
			}
			var uploaded int
			for _, call := range wireCalls(res.Wire, "POST", repoPath+"/changes") {
				h.wantExact(call, 200, "owner run: POST /changes accepted (baseline 200)")
				var body struct {
					Changes []json.RawMessage `json:"changes"`
				}
				if json.Unmarshal(call.ReqBody, &body) == nil {
					uploaded += len(body.Changes)
				}
			}
			h.assert(res.Step, "changes-upload-count", 2, uploaded,
				uploaded == 2, "exactly two portable groups uploaded (matter.created + content.created)")

			changesGets := wireCallsPrefix(res.Wire, "GET", repoPath+"/changes")
			h.assert(res.Step, "feed-pages", ">=1 GET /changes", len(changesGets), len(changesGets) >= 1,
				"owner pulled the feed after upload")
			for _, call := range changesGets {
				h.wantExact(call, 200, "owner run: GET /changes page (baseline 200)")
			}

			// A's exports are the portable units it captured; both must be
			// acked and the brief's must reference the spilled digest.
			exportsA := cA.exportGroups(h.t)
			h.assert(res.Step, "exports", 2, len(exportsA), len(exportsA) == 2,
				"two portable command groups exported for upload")
			acksA := cA.uploadAcks(h.t)
			h.assert(res.Step, "upload-acks", 2, len(acksA), len(acksA) == 2,
				"both groups acknowledged by the server (exchange_upload_ack)")
			briefSum := sha256.Sum256(briefBytes)
			briefDigest := hex.EncodeToString(briefSum[:])
			spillSeen := false
			for _, env := range exportsA {
				var ch struct {
					Source string `json:"source"`
				}
				var src struct {
					Actions []struct {
						Event struct {
							Type    string          `json:"Type"`
							Payload json.RawMessage `json:"Payload"`
						} `json:"Event"`
					} `json:"Actions"`
				}
				if json.Unmarshal([]byte(env), &ch) != nil || json.Unmarshal([]byte(ch.Source), &src) != nil {
					continue
				}
				for _, a := range src.Actions {
					if a.Event.Type != "content.created" {
						continue
					}
					var p struct {
						BlobRef string `json:"blob_ref"`
						SHA256  string `json:"sha256"`
						ByteLen int64  `json:"byte_len"`
					}
					if json.Unmarshal(a.Event.Payload, &p) == nil && p.BlobRef != "" {
						spillSeen = p.SHA256 == briefDigest && p.ByteLen == int64(len(briefBytes))
					}
				}
			}
			h.assert(res.Step, "spill-reference",
				map[string]any{"sha256": briefDigest, "byte_len": len(briefBytes)},
				spillSeen, spillSeen,
				"exported content.created names the spilled blob digest+length, not inline bytes")

			// ---- Server-side truth: the feed now carries both groups,
			// contiguous from sequence 1, uploaded by owner A's origin.
			ownerToken := s.Login("owner")
			feed := downloadAllChanges(t, s, ownerToken, "target")
			h.assert(res.Step, "server-feed", 2, len(feed), len(feed) == 2,
				"server feed holds exactly the two uploaded groups")
			if len(feed) == 2 {
				types := sourceEventTypes(feed)
				h.assert(res.Step, "feed-types", []string{"matter.created", "content.created"}, types,
					types[0] == "matter.created" && types[1] == "content.created",
					"feed order: birth then its content write")
				for i, f := range feed {
					h.assert(res.Step, "feed-origin", instA, f.InstallationID,
						f.InstallationID == instA, fmt.Sprintf("feed[%d] arrived via owner A's origin", i))
				}
			}

			// ---- Client B's first sync: receives both envelopes, cursor
			// to 2; the spilled brief classifies pending (bytes not yet
			// fetched — single-pass run has no catch-up loop).
			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: first sync run receives full feed")
			originPosts = wireCalls(res.Wire, "POST", repoPath+"/origins")
			if len(originPosts) >= 1 {
				h.wantExact(originPosts[0], 200, "member run: POST /origins (baseline 200)")
			}
			for _, call := range wireCallsPrefix(res.Wire, "GET", repoPath+"/changes") {
				h.wantExact(call, 200, "member run: GET /changes page (baseline 200)")
			}
			assertCursor(h, res.Step, cB, 2)
			inboxB := assertInboxMatchesFeed(h, res.Step, cB, feed)
			h.assert(res.Step, "member-pending-bytes", 2, len(inboxB),
				len(inboxB) == 2, "both envelopes retained; brief decision pending on blob bytes")
			h.assert(res.Step, "member-no-exports", 0, len(cB.exportGroups(h.t))+len(cB.uploadAcks(h.t)),
				len(cB.exportGroups(h.t))+len(cB.uploadAcks(h.t)) == 0,
				"member uploaded nothing — pure receiver")
			blobGets := wireCallsPrefix(res.Wire, "GET", repoPath+"/blobs/")
			h.assert(res.Step, "no-blob-yet", 0, len(blobGets), len(blobGets) == 0,
				"single-pass run does not fetch blobs for decisions created this pass")

			// ---- B's catch-up pass (`sync run --all` → RunExchangeCatchUp):
			// fetches the spilled blob, verifies digest+length, installs
			// the sidecar, then integrates the pending decision.
			res = cB.Run("plumbing", "sync", "run", "--all")
			h.wantExit(res, 0, "member: sync run --all catch-up fetches blob + integrates")
			blobGets = wireCallsPrefix(res.Wire, "GET", repoPath+"/blobs/"+briefDigest)
			h.assert(res.Step, "blob-fetch", 1, len(blobGets), len(blobGets) == 1,
				"catch-up GET /blobs/{digest} for the pending spilled content")
			for _, call := range blobGets {
				h.wantExact(call, 200, "member: GET blob bytes (baseline 200)")
			}

			// The installed sidecar must be byte-identical to what A wrote.
			blobs, _ := filepath.Glob(filepath.Join(cB.blobDir(h.t), "*"))
			var blobOK bool
			var blobDetail string
			if len(blobs) == 1 {
				data, err := os.ReadFile(blobs[0])
				blobOK = err == nil && bytes.Equal(data, briefBytes)
				blobDetail = fmt.Sprintf("%s sha256=%s bytes=%d", filepath.Base(blobs[0]), runner.SHA256Hex(data), len(data))
			} else {
				blobDetail = fmt.Sprintf("%d blob files", len(blobs))
			}
			h.assert(res.Step, "blob-bytes",
				map[string]any{"sha256": briefDigest, "bytes": len(briefBytes)},
				blobDetail, blobOK,
				"receiver's verified sidecar bytes are identical to the uploader's")

			// The birth materialized under the SAME identity on B — shared
			// business identity means the local node keeps the source id.
			nodesB := cB.nodeLocators(h.t)
			var nodeOK bool
			var nodeDetail string
			for _, n := range nodesB {
				if str(n["locator"]) == "conf-sync-matter" {
					nodeOK = str(n["id"]) == birth.ID && str(n["kind"]) == "matter"
					nodeDetail = fmt.Sprintf("id=%v kind=%v locator=%v", n["id"], n["kind"], n["locator"])
				}
			}
			h.assert(res.Step, "node-identity", birth.ID, nodeDetail, nodeOK,
				"member's store materialized the matter under the source identity")

			// ---- Two-client convergence at the durable layer: A
			// self-downloaded the same feed rows, so both inboxes must be
			// byte-identical, and a repeat pass changes nothing.
			assertInboxIdentical(h, res.Step, cA, cB)
			res = cB.Run("plumbing", "sync", "run", "--all")
			h.wantExit(res, 0, "member: idempotent re-run")
			assertCursor(h, res.Step, cB, 2)
			inboxAgain := cB.inbox(h.t)
			h.assert(res.Step, "idempotent-inbox", 2, len(inboxAgain), len(inboxAgain) == 2,
				"repeat pass retained no duplicates")
		},
	})
}

// ---------------------------------------------------------------------------
// Case 2: asymmetric history — adapter-seeded feed rows plus rows
// uploaded after client A synced; late joiner B obtains everything;
// both inboxes converge byte-identically.
// ---------------------------------------------------------------------------

func TestClientSyncAsymmetricHistory(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "clientjourneys.sync.asymmetric-history",
		Category:   "clientjourneys",
		ProfileRef: "public-profile.md §4 feed cursor/contiguity, §5.3 retained-evidence fidelity, §11.6; inventory step-08 asymmetric-history control",
		Requires:   []string{"feed_rows"},
		Scenario: func(caseID string) runner.ScenarioSpec {
			spec := sharedOrgScenario("conf-cj-asym-target")
			spec.FeedRows = map[string]int{"target": 105} // > one 100-row feed page
			return spec
		},
		Run: func(t *testing.T, s *cases.Session) {
			h := newHarness(t, s, "")
			defer h.finish()

			orgID := s.Manifest.Orgs["team"].ID
			repoID := s.Manifest.Repos["target"].ID

			ownerAcct := s.Account("owner")
			memberAcct := s.Account("member")

			// ---- Client A syncs FIRST, against the adapter-seeded 105-row
			// history (two feed pages + tail). Every seeded row classifies
			// as a retained conflict (empty birth payload) — receipt is
			// what this case proves, not integration.
			cA, cloneA, _, _ := pairedClient(h, "owner", ownerAcct.Email, s.Password("owner"), ownerAcct.UserID, orgID, repoID)
			res := cA.RunIn(cloneA, "plumbing", "sync", "run")
			h.wantExit(res, 0, "owner: first sync pulls seeded history")
			repoPath, err := s.RepoPath("target")
			if err != nil {
				t.Fatalf("clientjourneys %s: repo path: %v", s.ID, err)
			}
			feedPages := wireCallsPrefix(res.Wire, "GET", repoPath+"/changes")
			h.assert(res.Step, "seeded-pages", ">=3 GET /changes (100+5+empty)", len(feedPages), len(feedPages) >= 3,
				"105 seeded rows span multiple feed pages")
			for _, call := range feedPages {
				h.wantExact(call, 200, "owner: seeded feed page (baseline 200)")
			}
			assertCursor(h, res.Step, cA, 105)

			// ---- History grows AFTER A synced: the Session uploads two
			// more groups as the owner (seq 106,107).
			ownerToken := s.Login("owner")
			s.Pair(ownerToken, "target")
			instS, _ := s.InstallationID("target")
			src1 := s.SourceDocument("v1", "source/minimal-uniq.src.json", instS)
			src2 := s.SourceDocument("v1", "source/minimal-uniq.src.json", instS)
			up := s.UploadChanges(ownerToken, "target", src1, src2)
			s.WantStatusExact(up, 200, "two post-sync uploads accepted")

			// ---- Client B joins LATE: its very first sync must obtain
			// the complete 107-row history — seeded rows AND the rows
			// uploaded while only A had synced.
			cB, cloneB, _, _ := pairedClient(h, "member", memberAcct.Email, s.Password("member"), memberAcct.UserID, orgID, repoID)
			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: late join obtains full history")
			assertCursor(h, res.Step, cB, 107)

			feed := downloadAllChanges(t, s, ownerToken, "target")
			h.assert(res.Step, "server-feed-total", 107, len(feed), len(feed) == 107,
				"server feed: 105 seeded + 2 uploaded")
			assertInboxMatchesFeed(h, res.Step, cB, feed)

			// ---- A catches up on exactly the delta, then both clients
			// hold identical durable evidence for all 107 rows.
			res = cA.RunIn(cloneA, "plumbing", "sync", "run")
			h.wantExit(res, 0, "owner: catch-up sync obtains the delta")
			assertCursor(h, res.Step, cA, 107)
			assertInboxIdentical(h, res.Step, cA, cB)

			// ---- Idempotent: B's repeat pass retains nothing new.
			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: idempotent re-run")
			assertCursor(h, res.Step, cB, 107)
			inboxB := cB.inbox(h.t)
			h.assert(res.Step, "idempotent-inbox", 107, len(inboxB), len(inboxB) == 107,
				"repeat pass retained no duplicates across the full history")
		},
	})
}

// ---------------------------------------------------------------------------
// Case 3: denied access — membership revocation (404) and origin
// revocation (403) refuse the member client's sync while reads continue
// for authorized identities; restore returns to green (profile §11.6).
// ---------------------------------------------------------------------------

func TestClientSyncDeniedAccess(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "clientjourneys.sync.denied-access",
		Category:   "clientjourneys",
		ProfileRef: "public-profile.md §11.6 origin revocation + restore, §9 denial-as-not-found for non-members; inventory step-08 denied-access control",
		Requires:   []string{"mutate"},
		Scenario:   sharedOrgScenario("conf-cj-denied-target"),
		Run: func(t *testing.T, s *cases.Session) {
			h := newHarness(t, s, "")
			defer h.finish()

			orgID := s.Manifest.Orgs["team"].ID
			repoID := s.Manifest.Repos["target"].ID
			repoPath, err := s.RepoPath("target")
			if err != nil {
				t.Fatalf("clientjourneys %s: repo path: %v", s.ID, err)
			}
			memberAcct := s.Account("member")

			// Member client establishes its binding + origin first — a
			// green baseline and the repo_origins row revocation needs.
			cB, cloneB, bToken, _ := pairedClient(h, "member", memberAcct.Email, s.Password("member"), memberAcct.UserID, orgID, repoID)
			res := cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: baseline sync green before revocation")
			instB := cB.installationID(h.t)
			h.assert(res.Step, "installation-id", "uuid", instB, instB != "",
				"member's registered installation_id for the origin mutation")

			ownerToken := s.Login("owner")

			// ---- Leg 1: membership revocation. The member's token stays
			// valid (/api/me 200) but every org-scoped call denies as
			// not-found — the client's sync must fail, not silently pass.
			s.Mutate(runner.Mutation{Kind: runner.MutateRevokeMembership, Account: "member", Org: "team"})

			// Asymmetric control: the OWNER's feed read is unaffected.
			page := s.DownloadChanges(ownerToken, "target", 0)
			s.WantStatusClass(page.Result, 200, "2xx")

			// API-level pin with the member's own token: feed READ still
			// 200s? No — non-member loses org view entirely, so the read
			// denies too. Assert both directions explicitly.
			readRes := s.JSON("GET", repoPath+"/changes?after=0", bToken, nil)
			s.WantStatusExact(readRes, 404, "revoked member: feed read denies as not-found (baseline 404)")

			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExitNonZero(res, "revoked member: sync run must fail")
			meCalls := wireCalls(res.Wire, "GET", "/api/me")
			if len(meCalls) >= 1 {
				h.wantExact(meCalls[0], 200, "revoked member: token still authenticates (/api/me 200)")
			}
			originPosts := wireCalls(res.Wire, "POST", repoPath+"/origins")
			h.assert(res.Step, "denied-origins", ">=1 POST /origins", len(originPosts), len(originPosts) >= 1,
				"sync attempted origin re-registration before failing")
			for _, call := range originPosts {
				h.wantExact(call, 404, "revoked member: POST /origins denies as not-found (baseline 404)")
			}

			s.Mutate(runner.Mutation{Kind: runner.MutateRestoreMembership, Account: "member", Org: "team"})
			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: sync green again after membership restore")
			originPosts = wireCalls(res.Wire, "POST", repoPath+"/origins")
			if len(originPosts) >= 1 {
				h.wantExact(originPosts[0], 200, "restored member: POST /origins (baseline 200)")
			}

			// ---- Leg 2: origin revocation (profile §11.6). The member
			// keeps org access — feed reads continue — but THIS origin's
			// re-registration and uploads fail 403 until restored.
			s.Mutate(runner.Mutation{Kind: runner.MutateRevokeOrigin, Repo: "target", Origin: instB})

			// API-level: the member's feed read still succeeds while its
			// origin is revoked — reads and origin-uploads are separate gates.
			readRes = s.JSON("GET", repoPath+"/changes?after=0", bToken, nil)
			s.WantStatusClass(readRes, 200, "2xx")
			origRes := s.JSON("POST", repoPath+"/origins", bToken,
				map[string]string{"installation_id": instB})
			s.WantStatusExact(origRes, 403, "revoked origin: POST /origins refuses (baseline 403)")

			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExitNonZero(res, "origin-revoked: sync run must fail")
			originPosts = wireCalls(res.Wire, "POST", repoPath+"/origins")
			h.assert(res.Step, "revoked-origin-posts", ">=1 POST /origins", len(originPosts), len(originPosts) >= 1,
				"sync retried origin registration and was refused")
			for _, call := range originPosts {
				h.wantExact(call, 403, "revoked origin: POST /origins 403 (baseline 403)")
			}

			s.Mutate(runner.Mutation{Kind: runner.MutateRestoreOrigin, Repo: "target", Origin: instB})
			res = cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: sync green after origin restore (idempotent re-register)")
			originPosts = wireCalls(res.Wire, "POST", repoPath+"/origins")
			if len(originPosts) >= 1 {
				h.wantExact(originPosts[0], 200, "restored origin: POST /origins idempotent echo (baseline 200)")
			}
		},
	})
}

// ---------------------------------------------------------------------------
// Case 4: sync watch — foreground poller receives a feed change uploaded
// mid-watch; NDJSON cycle records + durable inbox prove live observation.
// ---------------------------------------------------------------------------

type watchCycleRecord struct {
	Type      string `json:"type"`
	Cycle     int    `json:"cycle"`
	Attempted int    `json:"attempted"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	Canceled  bool   `json:"canceled"`
	Repos     []struct {
		LocalRepo string `json:"local_repo"`
		Outcome   string `json:"outcome"`
		Reason    string `json:"reason"`
		Sent      int    `json:"sent"`
		Received  int    `json:"received"`
		Applied   int    `json:"applied"`
	} `json:"repos"`
	Reason string `json:"reason"`
}

func TestClientSyncWatchLiveFeed(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "clientjourneys.sync.watch-live-feed",
		Category:   "clientjourneys",
		ProfileRef: "public-profile.md §4 feed polling, §5.3 retained evidence; client watch --all NDJSON cycles; inventory step-08 watch",
		Scenario:   sharedOrgScenario("conf-cj-watch-target"),
		Run: func(t *testing.T, s *cases.Session) {
			h := newHarness(t, s, "")
			defer h.finish()

			orgID := s.Manifest.Orgs["team"].ID
			repoID := s.Manifest.Repos["target"].ID
			repoPath, err := s.RepoPath("target")
			if err != nil {
				t.Fatalf("clientjourneys %s: repo path: %v", s.ID, err)
			}
			memberAcct := s.Account("member")

			// Member client pairs and reaches a green baseline cursor.
			cB, cloneB, _, _ := pairedClient(h, "member", memberAcct.Email, s.Password("member"), memberAcct.UserID, orgID, repoID)
			res := cB.RunIn(cloneB, "plumbing", "sync", "run")
			h.wantExit(res, 0, "member: baseline sync before watch")
			assertCursor(h, res.Step, cB, 0)

			// Session-side uploader prepared; the change lands MID-watch.
			ownerToken := s.Login("owner")
			s.Pair(ownerToken, "target")
			instS, _ := s.InstallationID("target")
			liveSrc := s.SourceDocument("v1", "source/minimal-uniq.src.json", instS)

			// ---- Bounded watch: timeout(1) delivers SIGTERM after 18s;
			// the client catches it, emits the stopped record, exits.
			// timeout's own exit status is 124 — the deterministic signal
			// that the bound fired.
			bin := ensureClientBinary(t)
			timeoutBin, err := exec.LookPath("timeout")
			if err != nil {
				t.Fatalf("clientjourneys %s: watch bounding needs timeout(1) on PATH", s.ID)
			}
			watchDir := cB.Mkdir("watchcwd")
			resCh := make(chan *ExecResult, 1)
			go func() {
				resCh <- cB.RunExternal(watchDir, timeoutBin, "-s", "TERM", "-k", "5s", "18s",
					bin, "plumbing", "sync", "watch", "--all",
					"--interval", "500ms", "--repo-timeout", "20s", "--json")
			}()

			// Let several cycles complete, then upload the live change.
			time.Sleep(4 * time.Second)
			up := s.UploadChanges(ownerToken, "target", liveSrc)
			s.WantStatusExact(up, 200, "live change uploaded while watch runs")

			watchRes := <-resCh
			h.wantExit(watchRes, 124, "timeout(1) exit 124 after SIGTERM bound")

			// ---- NDJSON transcript: >=3 completed cycles, a stopped
			// record, zero failed repos, and at least one cycle that
			// reports received work (the mid-watch upload).
			var cycles, stopped, failedRepos int
			var sawLiveReceive bool
			for _, line := range strings.Split(strings.TrimSpace(watchRes.Stdout), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var rec watchCycleRecord
				if json.Unmarshal([]byte(line), &rec) != nil {
					continue
				}
				switch rec.Type {
				case "cycle":
					cycles++
					// The shutdown cycle is marked canceled: a repo
					// attempt in flight when SIGTERM lands reports
					// "failed" with the context error — the documented
					// "committed progress retained" path, not a contract
					// violation. Only completed cycles count failures.
					if !rec.Canceled {
						failedRepos += rec.Failed
					}
					for _, r := range rec.Repos {
						if r.Outcome == "succeeded" && r.Received > 0 {
							sawLiveReceive = true
						}
					}
				case "stopped":
					stopped++
				}
			}
			h.assert(watchRes.Step, "watch-cycles", ">=3 cycle records", cycles, cycles >= 3,
				"watch completed multiple poll cycles under the interval")
			h.assert(watchRes.Step, "watch-stopped", 1, stopped, stopped == 1,
				"SIGTERM produced the stopped record (committed progress retained)")
			h.assert(watchRes.Step, "watch-failed", 0, failedRepos, failedRepos == 0,
				"no repo outcome reported failed across all cycles")
			h.assert(watchRes.Step, "watch-live-receive", true, sawLiveReceive, sawLiveReceive,
				"a cycle reported received>0 — the mid-watch upload was observed live")

			// Wire: repeated feed polls all succeeded; origins re-registered.
			feedGets := wireCallsPrefix(watchRes.Wire, "GET", repoPath+"/changes")
			h.assert(watchRes.Step, "watch-polls", ">=3 GET /changes", len(feedGets), len(feedGets) >= 3,
				"watch polled the feed every cycle through the proxy")
			for _, call := range feedGets {
				h.wantExact(call, 200, "watch: GET /changes poll (baseline 200)")
			}

			// ---- Durable result: the live change is in B's inbox,
			// field-identical to the feed row, cursor advanced to 1.
			feed := downloadAllChanges(t, s, ownerToken, "target")
			s.Assert(up.Step, "feed", map[string]any{"changes": 1}, map[string]any{"changes": len(feed)},
				len(feed) == 1, "server feed holds exactly the mid-watch upload")
			assertCursor(h, watchRes.Step, cB, 1)
			assertInboxMatchesFeed(h, watchRes.Step, cB, feed)
		},
	})
}
