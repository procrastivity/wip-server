package feedblob

import (
	"bytes"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// ownerRepoScenario provisions one account with one adapter-created repo
// in its personal org — the minimal state every exchange/blob case needs
// (repos for non-creation journeys are adapter state, origin:"adapter";
// §2.4 rule 3).
func ownerRepoScenario() runner.ScenarioSpec {
	return runner.ScenarioSpec{
		Accounts: []runner.AccountSpec{{Role: "owner"}},
		Repos:    []runner.RepoSpec{{Ref: "repo", Org: "owner"}},
	}
}

// uniqSource loads minimal-uniq.src.json with fresh ULIDs/UUIDs — every
// call yields a distinct valid origin group (§4.4 placeholders).
func uniqSource(t *testing.T, s *cases.Session, inst string) []byte {
	t.Helper()
	return s.SourceDocument("v1", "source/minimal-uniq.src.json", inst)
}

// TestFeedblobExchangeRoundtrip is the J9→J10 happy path: a two-change
// batch uploads atomically, the feed serves both rows contiguous from
// sequence 1, sources round-trip byte-exact (§6.7), and the tail page is
// an empty cursor==after page (§6.6).
func TestFeedblobExchangeRoundtrip(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.exchange.roundtrip",
		Category:   "exchange",
		ProfileRef: "contract/profile/public-profile.md §4 J9–J10; §5.1; §6.4–§6.7",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")
			s.Pair(token, "repo")
			inst, _ := s.InstallationID("repo")

			src1 := uniqSource(t, s, inst)
			src2 := uniqSource(t, s, inst)
			g1, g2 := groupIDOf(t, src1), groupIDOf(t, src2)
			if g1 == g2 {
				t.Fatalf("feedblob %s: fixture bug — two uniq sources share group_id %s", s.ID, g1)
			}

			up := s.UploadChanges(token, "repo", src1, src2)
			s.WantStatusClass(up, 200, "2xx")

			page := s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)

			// Both changes committed, in upload order, byte-exact (§6.7).
			s.Assert(page.Result.Step, "feed-count",
				map[string]any{"changes": 2}, map[string]any{"changes": len(page.Changes)},
				len(page.Changes) == 2, "batch published both changes")
			if len(page.Changes) == 2 {
				s.Assert(page.Result.Step, "feed", g1, page.Changes[0].GroupID,
					page.Changes[0].GroupID == g1, "first feed row is batch change 1")
				s.Assert(page.Result.Step, "feed", g2, page.Changes[1].GroupID,
					page.Changes[1].GroupID == g2, "second feed row is batch change 2")
				s.AssertSourceBytesEqual(page, 0, src1)
				s.AssertSourceBytesEqual(page, 1, src2)
			}

			// Tail page: cursor caught up → empty page echoes after (§6.6).
			tail := s.DownloadChanges(token, "repo", page.Cursor)
			s.WantStatusClass(tail.Result, 200, "2xx")
			s.AssertFeedContiguous(tail)
			s.Assert(tail.Result.Step, "feed", map[string]any{"changes": 0},
				map[string]any{"changes": len(tail.Changes)},
				len(tail.Changes) == 0, "tail page is empty once cursor is caught up")
		},
	})
}

// TestFeedblobExchangeSourceByteFidelity pins §6.7/§7.2 — the profile's
// "single most important representation invariant": changes[].source is
// an opaque JSON-encoded STRING that MUST round-trip byte-identically
// through store → feed → client. Any trimming, re-encoding, reordering
// or unicode normalization is a REQUIRED-property violation the client
// detects as "committed feed changed".
//
// The canonical control (no insignificant edge whitespace — what the
// real client emits via json.Marshal) MUST pass. Variants carrying
// insignificant leading/trailing whitespace are equally part of the
// submitted bytes and MUST round-trip identically; a server that
// normalizes request input (e.g. Laravel TrimStrings middleware)
// violates this. The same normalization also breaks §5.2: a retry whose
// source differs ONLY in edge whitespace is byte-different and MUST
// conflict — never silently dedupe to the stored row.
func TestFeedblobExchangeSourceByteFidelity(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.exchange.source-byte-fidelity",
		Category:   "exchange",
		ProfileRef: "contract/profile/public-profile.md §4 J9–J10; §5.2; §6.7; §7.2",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")
			s.Pair(token, "repo")
			inst, _ := s.InstallationID("repo")

			// Control: canonical source bytes (fresh group).
			canon := uniqSource(t, s, inst)
			upC := s.UploadChanges(token, "repo", canon)
			s.WantStatusClass(upC, 200, "2xx")

			// Two fresh groups carrying insignificant edge whitespace:
			// trailing '\n' and leading ' '. Both are valid JSON — the
			// whitespace is part of the opaque source string.
			trail := uniqSource(t, s, inst)
			trailVar := append(append([]byte{}, trail...), '\n')
			lead := uniqSource(t, s, inst)
			leadVar := append([]byte(" "), lead...)
			upT := s.UploadChanges(token, "repo", trailVar)
			s.WantStatusClass(upT, 200, "2xx")
			upL := s.UploadChanges(token, "repo", leadVar)
			s.WantStatusClass(upL, 200, "2xx")

			// §5.2 facet: same (repo, installation_id, group_id) with
			// byte-different source MUST be an explicit conflict. The
			// whitespace variant shares the canonical group's ids, so
			// this is a conflicting retry — contract 409/422. Baseline
			// trims the string before comparing and returns the
			// idempotent replay (200) → REQUIRED violation, recorded
			// with an unpinned baseline so the fail verdict lands.
			conf := uniqSource(t, s, inst)
			up1 := s.UploadChanges(token, "repo", conf)
			s.WantStatusClass(up1, 200, "2xx")
			confVar := append(append([]byte{}, conf...), '\n')
			up2 := s.UploadChanges(token, "repo", confVar)
			s.ExpectStatus(up2, 0, cases.StatusIn(409, 422),
				"same identity + byte-different source MUST conflict (§5.2); baseline returns 200 idempotent replay — it normalizes the source string's edge whitespace before comparing")

			page := s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)
			// Four committed groups: canon, trailing-ws, leading-ws, conf
			// (its whitespace retry must not add a row either way).
			s.Assert(page.Result.Step, "feed-count",
				map[string]any{"changes": 4}, map[string]any{"changes": len(page.Changes)},
				len(page.Changes) == 4, "four groups committed; whitespace retry added no row")

			assertSourceAt := func(group string, want []byte) {
				t.Helper()
				idx := -1
				for i, ch := range page.Changes {
					if ch.GroupID == group {
						idx = i
						break
					}
				}
				if idx < 0 {
					s.Assert(page.Result.Step, "source-present", group, "<absent>", false,
						"group missing from feed — cannot verify byte fidelity")
					return
				}
				s.AssertSourceBytesEqual(page, idx, want)
			}
			assertSourceAt(groupIDOf(t, canon), canon)
			assertSourceAt(groupIDOf(t, trail), trailVar)
			assertSourceAt(groupIDOf(t, lead), leadVar)
			assertSourceAt(groupIDOf(t, conf), conf)
		},
	})
}

// TestFeedblobExchangePagination proves cursor semantics across page
// boundaries with adapter-seeded feed rows (§2.4 FeedRows — used ONLY
// because this case is download/pagination-focused): every page is
// contiguous, sequences run 1..N globally with no gaps or repeats, and
// the feed terminates in an empty cursor==after page. Page-size agnostic
// — a conforming server may choose any page size (profile §4 J10, B).
func TestFeedblobExchangePagination(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.exchange.pagination",
		Category:   "exchange",
		ProfileRef: "contract/profile/public-profile.md §4 J10; §6.6",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}},
			Repos:    []runner.RepoSpec{{Ref: "repo", Org: "owner"}},
			FeedRows: map[string]int{"repo": 105}, // > baseline page size 100 (server §7.4, B)
		},
		Requires: []string{"feed_rows"},
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")

			feed := downloadAll(t, s, token, "repo")

			// Global contiguity: sequences are exactly 1..105 in order —
			// no gaps, no repeats, no cursor skips across page boundaries.
			want := make([]int64, 105)
			for i := range want {
				want[i] = int64(i + 1)
			}
			got := feedSequences(feed)
			ok := len(got) == len(want)
			if ok {
				for i := range want {
					if got[i] != want[i] {
						ok = false
						break
					}
				}
			}
			lastStep := s.LastStep()
			s.Assert(lastStep, "feed-sequences", want, got, ok,
				"feed sequences are globally contiguous 1..105 across pages (§6.6)")
		},
	})
}

// TestFeedblobExchangeAtomicBatch pins §6.4 atomic batch publication: a
// batch whose LAST change is structurally invalid must publish NOTHING —
// no subset of the batch may appear in the feed and the cursor must not
// move. Whether the server rejects the malformed source at all is
// baseline policy (422 rules are B, profile §4 J9); the REQUIRED
// invariant is all-or-nothing, so the feed assertion is adaptive: a
// rejected batch leaves zero rows, an accepted batch leaves all rows.
func TestFeedblobExchangeAtomicBatch(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.exchange.atomic-batch",
		Category:   "exchange",
		ProfileRef: "contract/profile/public-profile.md §4 J9; §6.4",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")
			s.Pair(token, "repo")
			inst, _ := s.InstallationID("repo")

			src1 := uniqSource(t, s, inst)
			src2 := uniqSource(t, s, inst)
			bad := s.SourceDocument("v1", "source/invalid-structural.src.json", inst)
			g1, g2, gb := groupIDOf(t, src1), groupIDOf(t, src2), groupIDOf(t, bad)

			// Multi-op batch, invalid op LAST: earlier valid ops must not
			// survive a rejected batch (§6.4 all-or-nothing).
			up := s.UploadChanges(token, "repo", src1, src2, bad)
			// Baseline pin 422 (structural source validation, server §7.3).
			// Contract: accept-or-reject are both legal (422 strictness is
			// B) — atomicity is asserted on the feed below, not the status.
			s.ExpectStatus(up, 422, cases.AnyStatus(),
				"invalid tail op: baseline 422; contract allows accept or reject — feed must be all-or-nothing")

			feed := downloadAll(t, s, token, "repo")
			counts := groupCounts(feed)
			present := 0
			for _, g := range []string{g1, g2, gb} {
				if counts[g] > 0 {
					present++
				}
			}
			rejected := up.Status < 200 || up.Status >= 300
			// Rejected ⇒ zero batch groups visible; accepted ⇒ all three.
			// A partial count (1–2) is a REQUIRED-property violation → fail.
			wantPresent := 3
			if rejected {
				wantPresent = 0
			}
			ok := present == wantPresent && len(feed) == wantPresent
			for _, g := range []string{g1, g2, gb} {
				if counts[g] > 1 {
					ok = false
				}
			}
			// Sequences must still be contiguous from 1 with no cursor gap.
			seqs := feedSequences(feed)
			for i, sq := range seqs {
				if sq != int64(i+1) {
					ok = false
					break
				}
			}
			s.Assert(s.LastStep(), "atomic-batch",
				map[string]any{"batch_groups_present": wantPresent, "rejected": rejected},
				map[string]any{"batch_groups_present": present, "feed_rows": len(feed), "sequences": seqs},
				ok, "batch publication is all-or-nothing; no partial rows, no cursor gaps (§6.4)")

			// State proof: re-upload the two valid ops alone. Rejected ⇒
			// they publish fresh at sequences 1–2 (a leaked partial
			// publish would have advanced exchange_sequence and opened a
			// gap). Accepted ⇒ they are exact retries of rows the batch
			// already committed, so the feed keeps all three groups —
			// never duplicated, never partially rolled back.
			up2 := s.UploadChanges(token, "repo", src1, src2)
			s.WantStatusClass(up2, 200, "2xx")
			page := s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)
			wantRows := 3
			if rejected {
				wantRows = 2
			}
			s.Assert(page.Result.Step, "feed-count",
				map[string]any{"changes": wantRows, "rejected": rejected},
				map[string]any{"changes": len(page.Changes)},
				len(page.Changes) == wantRows,
				"post-batch feed matches the all-or-nothing outcome")
			if len(page.Changes) >= 2 {
				s.AssertSourceBytesEqual(page, 0, src1)
				s.AssertSourceBytesEqual(page, 1, src2)
			}
		},
	})
}

// TestFeedblobExchangeRetries pins §5.1–§5.2 for the changes feed:
//
//   - exact retry (same installation_id+group_id, identical source) is
//     idempotent: any 2xx, no new row, no sequence advance, no feed
//     duplication — including under concurrent replay;
//   - conflicting retry (same identity, different source bytes) is an
//     explicit conflict (409 class), never silent acceptance;
//   - concurrent uploads of distinct groups still yield a contiguous
//     feed (sequence allocation is serialized per repo).
func TestFeedblobExchangeRetries(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.exchange.retries",
		Category:   "exchange",
		ProfileRef: "contract/profile/public-profile.md §4 J9; §5.1–§5.2; §6.4–§6.7",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")
			s.Pair(token, "repo")
			inst, _ := s.InstallationID("repo")

			src := uniqSource(t, s, inst)
			g := groupIDOf(t, src)

			up1 := s.UploadChanges(token, "repo", src)
			s.WantStatusClass(up1, 200, "2xx")
			page := s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)
			if len(page.Changes) != 1 {
				t.Fatalf("feedblob %s: expected 1 feed row after first upload, got %d", s.ID, len(page.Changes))
			}
			seq1 := page.Changes[0].Sequence
			s.AssertSourceBytesEqual(page, 0, src)

			// Exact retry — sequential (§5.1 idempotent replay).
			up2 := s.UploadChanges(token, "repo", src)
			s.WantStatusClass(up2, 200, "2xx")
			page = s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)
			counts := groupCounts(page.Changes)
			ok := len(page.Changes) == 1 && counts[g] == 1 && page.Changes[0].Sequence == seq1
			s.Assert(page.Result.Step, "retry-exact",
				map[string]any{"rows": 1, "sequence": seq1},
				map[string]any{"rows": len(page.Changes), "sequence": pageCursorSeq(page)},
				ok, "exact retry: no new row, no sequence advance, no feed duplication (§5.1)")

			// Exact retry — concurrent replays of the same envelope.
			const nReplay = 4
			results := make([]*runner.Result, nReplay)
			parallelFor(nReplay, func(i int) {
				results[i] = s.UploadChanges(token, "repo", src)
			})
			for i, res := range results {
				s.WantStatusClass(res, 200, "2xx")
				_ = i
			}
			page = s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)
			counts = groupCounts(page.Changes)
			ok = len(page.Changes) == 1 && counts[g] == 1 && page.Changes[0].Sequence == seq1
			s.Assert(page.Result.Step, "retry-exact-concurrent",
				map[string]any{"rows": 1, "replays": nReplay},
				map[string]any{"rows": len(page.Changes), "group_count": counts[g]},
				ok, "concurrent exact retries dedupe to the original row (§5.1)")

			// Conflicting retry — same (repo, installation_id, group_id),
			// different source bytes → explicit conflict, never 2xx (§5.2).
			conflict := bytes.Replace(src, []byte(`"minimal-uniq"`), []byte(`"conflicting-payload"`), 1)
			if !bytesChanged(src, conflict) {
				t.Fatalf("feedblob %s: fixture bug — conflict mutation was a no-op", s.ID)
			}
			upC := s.UploadChanges(token, "repo", conflict)
			s.WantStatusIn(upC, 409, 409, 422)
			page = s.DownloadChanges(token, "repo", 0)
			s.WantStatusClass(page.Result, 200, "2xx")
			s.AssertFeedContiguous(page)
			counts = groupCounts(page.Changes)
			ok = len(page.Changes) == 1 && counts[g] == 1
			s.Assert(page.Result.Step, "retry-conflict",
				map[string]any{"rows": 1, "unchanged_source": true},
				map[string]any{"rows": len(page.Changes), "group_count": counts[g]},
				ok, "conflicting retry rejected; committed source unchanged (§5.2, §6.7)")
			if len(page.Changes) == 1 {
				s.AssertSourceBytesEqual(page, 0, src)
			}

			// Concurrent DISTINCT groups: sequence allocation under the
			// repo lock must still produce a gap-free feed (§6.4, §6.6).
			const nDistinct = 3
			distinct := make([][]byte, nDistinct)
			for i := range distinct {
				distinct[i] = uniqSource(t, s, inst)
			}
			dresults := make([]*runner.Result, nDistinct)
			parallelFor(nDistinct, func(i int) {
				dresults[i] = s.UploadChanges(token, "repo", distinct[i])
			})
			for _, res := range dresults {
				s.WantStatusClass(res, 200, "2xx")
			}
			feed := downloadAll(t, s, token, "repo")
			// Expect 1 original + nDistinct new rows, sequences 1..N.
			wantN := 1 + nDistinct
			seqs := feedSequences(feed)
			ok = len(seqs) == wantN
			if ok {
				for i, sq := range seqs {
					if sq != int64(i+1) {
						ok = false
						break
					}
				}
			}
			present := groupCounts(feed)
			for _, srcD := range distinct {
				if present[groupIDOf(t, srcD)] != 1 {
					ok = false
				}
			}
			s.Assert(s.LastStep(), "concurrent-distinct",
				map[string]any{"rows": wantN, "contiguous_from_1": true},
				map[string]any{"rows": len(seqs), "sequences": seqs},
				ok, "concurrent distinct uploads commit with gap-free sequences (§6.4, §6.6)")
		},
	})
}

// pageCursorSeq renders the page's single row sequence for evidence (or
// nil when the page is empty) — observed-side detail only.
func pageCursorSeq(page *cases.FeedPage) any {
	if page == nil || len(page.Changes) == 0 {
		return nil
	}
	return page.Changes[0].Sequence
}
