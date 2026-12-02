package feedblob

import (
	"strconv"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// blobMaxBytes is the profile §6.1 durable-byte boundary: the server MUST
// accept exactly 32 MiB and MUST reject anything above.
const blobMaxBytes = 32 << 20 // 33554432

// TestFeedblobBlobsRoundtrip is the J11 happy path: PUT stores verified
// bytes (201 created on baseline), GET serves them byte-exact with the
// digest header, and an exact replay is idempotent without overwriting
// verified bytes (§5.1, §6.2–§6.3).
func TestFeedblobBlobsRoundtrip(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.blobs.roundtrip",
		Category:   "blobs",
		ProfileRef: "contract/profile/public-profile.md §4 J11; §5.1; §6.1–§6.3",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")

			body := s.Gen("random:feedblob-roundtrip:4096")
			digest := digestOf(body)

			put := putBlob(t, s, token, "repo", digest, intPtr(len(body)), body)
			// Baseline: 201 {"created":true}; contract accepts 200 or 201
			// ("200 and 201 both = stored", profile §4 J11).
			s.ExpectStatus(put, 201, cases.StatusIn(200, 201), "first PUT stores the blob")

			get := getBlob(t, s, token, "repo", digest)
			s.WantStatusClass(get, 200, "2xx")
			assertBlobBytes(t, s, get, body, "GET returns the exact uploaded bytes (§6.3)")
			assertXBlobSHA256(t, s, get, digest)

			// Exact replay: same digest + identical bytes + length →
			// idempotent success, verified bytes never overwritten (§5.1, §6.2).
			replay := putBlob(t, s, token, "repo", digest, intPtr(len(body)), body)
			s.ExpectStatus(replay, 200, cases.StatusIn(200, 201),
				"exact replay: baseline 200 {\"created\":false}; contract accepts 200|201")

			get2 := getBlob(t, s, token, "repo", digest)
			s.WantStatusClass(get2, 200, "2xx")
			assertBlobBytes(t, s, get2, body, "replay did not disturb verified bytes")
		},
	})
}

// TestFeedblobBlobsBoundary32MiB pins the §6.1 exact boundary: a blob of
// EXACTLY 33554432 bytes (declared length and body) MUST be accepted and
// served byte-exact; a body one byte over MUST be rejected non-2xx (413
// baseline). Declared-length cap probes (length outside 1..33554432 →
// 422 baseline) ride along — they are cheap and boundary-adjacent.
func TestFeedblobBlobsBoundary32MiB(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.blobs.boundary-32mib",
		Category:   "blobs",
		ProfileRef: "contract/profile/public-profile.md §4 J11; §6.1",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")

			// At the limit: exactly 32 MiB, declared and actual (§6.1 —
			// the limit is INCLUSIVE; the unchanged client emits this size).
			bodyMax := s.Gen("zero-filled:33554432")
			dMax := digestOf(bodyMax)
			put := putBlob(t, s, token, "repo", dMax, intPtr(blobMaxBytes), bodyMax)
			s.ExpectStatus(put, 201, cases.StatusIn(200, 201),
				"exactly 32 MiB MUST be accepted (§6.1 hard requirement)")

			get := getBlob(t, s, token, "repo", dMax)
			s.WantStatusClass(get, 200, "2xx")
			assertBlobBytes(t, s, get, bodyMax, "32 MiB blob GETs byte-exact")
			assertXBlobSHA256(t, s, get, dMax)

			// One byte over: declared length stays valid (33554432) but the
			// body exceeds the cap → non-2xx rejection (413 baseline,
			// server §8.1). Contract: any 4xx client-error rejection.
			bodyOver := s.Gen("zero-filled:33554433")
			dOver := digestOf(bodyOver)
			putOver := putBlob(t, s, token, "repo", dOver, intPtr(blobMaxBytes), bodyOver)
			s.ExpectStatus(putOver, 413, cases.StatusClass("4xx"),
				"body >32 MiB MUST be rejected (§6.1); baseline 413")

			// The rejected oversize blob must not exist.
			getOver := getBlob(t, s, token, "repo", dOver)
			s.ExpectStatus(getOver, 404, cases.AnyStatus(),
				"oversize blob absent afterwards (baseline 404; any non-verified-200 tolerated)")
			s.Assert(getOver.Step, "blob-absent",
				map[string]any{"served": "non-200"},
				map[string]any{"status": getOver.Status},
				getOver.Status != 200, "rejected oversize blob MUST NOT be served")

			// Declared-length cap probes — cheap, small bodies; the
			// length rule 1..33554432 is validated before the body is
			// trusted (server §8.1 → 422 baseline).
			probe := s.Gen("random:feedblob-lenprobe:8")
			d0 := digestOf(probe)
			putLen0 := putBlob(t, s, token, "repo", d0, intPtr(0), probe)
			s.ExpectStatus(putLen0, 422, cases.StatusClass("4xx"), "length=0 rejected (min:1)")

			putLenOver := putBlob(t, s, token, "repo", d0, intPtr(blobMaxBytes+1), probe)
			s.ExpectStatus(putLenOver, 422, cases.StatusClass("4xx"),
				"declared length >32 MiB rejected (max rule)")

			putNoLen := putBlob(t, s, token, "repo", d0, nil, probe)
			s.ExpectStatus(putNoLen, 422, cases.StatusClass("4xx"), "missing length rejected (required)")
		},
	})
}

// TestFeedblobBlobsRejects pins the §4 J11/§5.2/§6.2 verification
// rejects: body length ≠ declared length, sha256(body) ≠ digest, and a
// malformed digest path segment — all non-2xx (422/404 baseline), and
// none may disturb a previously accepted blob at the same identity
// (invalid writes cannot replace accepted bytes).
func TestFeedblobBlobsRejects(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.blobs.rejects",
		Category:   "blobs",
		ProfileRef: "contract/profile/public-profile.md §4 J11; §5.2; §6.2",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")

			// Short body: declared length exceeds actual bytes → 422.
			bodyShort := s.Gen("random:feedblob-short-body:255")
			putShort := putBlob(t, s, token, "repo", digestOf(bodyShort), intPtr(256), bodyShort)
			s.ExpectStatus(putShort, 422, cases.StatusClass("4xx"), "body shorter than declared length → 422")

			// Long body: actual bytes exceed declared length → 422.
			bodyLong := s.Gen("random:feedblob-long-body:256")
			putLong := putBlob(t, s, token, "repo", digestOf(bodyLong), intPtr(255), bodyLong)
			s.ExpectStatus(putLong, 422, cases.StatusClass("4xx"), "body longer than declared length → 422")

			// Wrong digest: honest length, path digest of OTHER content →
			// the server MUST verify sha256(body)==digest before commit (§6.2).
			bodyA := s.Gen("random:feedblob-wrongdigest-a:512")
			bodyB := s.Gen("random:feedblob-wrongdigest-b:512")
			putWrong := putBlob(t, s, token, "repo", digestOf(bodyB), intPtr(len(bodyA)), bodyA)
			s.ExpectStatus(putWrong, 422, cases.StatusClass("4xx"), "sha256(body) != digest → 422")

			// Malformed digest path segment: route constraint [0-9a-f]{64}
			// → 404 (server §8 route constraint, baseline).
			putBadDigest := putBlob(t, s, token, "repo", "zz-not-a-digest", intPtr(4), []byte("test"))
			s.ExpectStatus(putBadDigest, 404, cases.StatusClass("4xx"), "non-hex digest path → 404")

			// Invalid writes cannot replace accepted bytes (§6.2, step-05
			// acceptance): accept a blob, then hammer the SAME (repo,
			// digest) identity with rejected writes — a wrong-body PUT
			// (422) and a conflicting declared length (409) — and prove
			// GET still serves the originally accepted bytes.
			good := s.Gen("random:feedblob-clobber:1024")
			dGood := digestOf(good)
			putGood := putBlob(t, s, token, "repo", dGood, intPtr(len(good)), good)
			s.ExpectStatus(putGood, 201, cases.StatusIn(200, 201), "control PUT accepted")

			evil := s.Gen("random:feedblob-evil:1024")
			putEvil := putBlob(t, s, token, "repo", dGood, intPtr(len(good)), evil)
			s.ExpectStatus(putEvil, 422, cases.StatusClass("4xx"),
				"wrong-body PUT at accepted digest → 422 (§5.2 note: digest≠sha256(body))")

			putConflict := putBlob(t, s, token, "repo", dGood, intPtr(len(good)+1), evil)
			s.ExpectStatus(putConflict, 409, cases.StatusClass("4xx"),
				"same digest, different declared byte_length → explicit conflict (§5.2)")

			get := getBlob(t, s, token, "repo", dGood)
			s.WantStatusClass(get, 200, "2xx")
			assertBlobBytes(t, s, get, good,
				"rejected writes did not clobber the accepted blob (§6.2)")
			assertXBlobSHA256(t, s, get, dGood)
		},
	})
}

// TestFeedblobBlobsDuplicateConcurrent pins §5.1/§6.2 under repetition
// and concurrency: sequential duplicate PUTs are idempotent (201 then
// 200 baseline), concurrent PUTs of the SAME digest all succeed without
// clobbering, and concurrent PUTs of DIFFERENT digests all land —
// pinning the baseline's no-reject-under-concurrency behavior.
func TestFeedblobBlobsDuplicateConcurrent(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.blobs.duplicate-concurrent",
		Category:   "blobs",
		ProfileRef: "contract/profile/public-profile.md §4 J11; §5.1; §6.2",
		Scenario:   ownerRepoScenario(),
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")

			// Sequential duplicate: first 201, replay 200 (baseline pins).
			body := s.Gen("random:feedblob-dup:2048")
			digest := digestOf(body)
			put1 := putBlob(t, s, token, "repo", digest, intPtr(len(body)), body)
			s.ExpectStatus(put1, 201, cases.StatusIn(200, 201), "first PUT → 201 created (baseline)")
			put2 := putBlob(t, s, token, "repo", digest, intPtr(len(body)), body)
			s.ExpectStatus(put2, 200, cases.StatusIn(200, 201), "duplicate PUT → 200 replay (baseline)")
			get := getBlob(t, s, token, "repo", digest)
			s.WantStatusClass(get, 200, "2xx")
			assertBlobBytes(t, s, get, body, "duplicate PUTs left verified bytes intact")

			// Concurrent PUTs of the SAME digest+bytes (fresh digest so all
			// race the first write): every request must succeed — the
			// baseline serializes on the repo lock and replays idempotently.
			// Baseline status mix (201 vs 200) is nondeterministic → unpinned.
			bodyC := s.Gen("random:feedblob-conc-same:2048")
			dC := digestOf(bodyC)
			const nSame = 6
			sameResults := make([]*runner.Result, nSame)
			parallelFor(nSame, func(i int) {
				sameResults[i] = putBlob(t, s, token, "repo", dC, intPtr(len(bodyC)), bodyC)
			})
			for _, res := range sameResults {
				s.ExpectStatus(res, 0, cases.StatusIn(200, 201),
					"concurrent same-digest PUTs: all succeed, none rejected")
			}
			getC := getBlob(t, s, token, "repo", dC)
			s.WantStatusClass(getC, 200, "2xx")
			assertBlobBytes(t, s, getC, bodyC, "concurrent same-digest PUT stored exact bytes")

			// Concurrent PUTs of DIFFERENT digests: independent (repo_id,
			// digest) identities — all must land (baseline: no reject,
			// no last-writer-wins loss).
			const nDiff = 4
			diffBodies := make([][]byte, nDiff)
			diffDigests := make([]string, nDiff)
			diffResults := make([]*runner.Result, nDiff)
			for i := range diffBodies {
				diffBodies[i] = s.Gen("random:feedblob-conc-diff-" + strconv.Itoa(i) + ":1024")
				diffDigests[i] = digestOf(diffBodies[i])
			}
			parallelFor(nDiff, func(i int) {
				diffResults[i] = putBlob(t, s, token, "repo", diffDigests[i], intPtr(len(diffBodies[i])), diffBodies[i])
			})
			for _, res := range diffResults {
				s.ExpectStatus(res, 0, cases.StatusIn(200, 201),
					"concurrent different-digest PUTs: all succeed")
			}
			for i := range diffBodies {
				getI := getBlob(t, s, token, "repo", diffDigests[i])
				s.WantStatusClass(getI, 200, "2xx")
				assertBlobBytes(t, s, getI, diffBodies[i],
					"concurrent different-digest PUT stored exact bytes")
			}
		},
	})
}

// seedPlan describes one adapter-seeded blob plus the Go-side "correct"
// bytes used for repair PUTs. The seed's claimed digest IS the honest
// sha256 of body — the adapter stores WRONG/MISSING/SHORT/OVERSIZED
// content under that claim, modelling corruption the PUT path cannot
// produce (§2.4).
type seedPlan struct {
	name    string
	variant runner.SeedVariant
	body    []byte
	digest  string
}

// seedPlans returns the deterministic corruption/repair fixture set.
// cases.Generate output is reproducible, so the Scenario func and the
// case body compute identical bytes/digests without sharing state.
func seedPlans() []seedPlan {
	specs := []struct {
		name    string
		variant runner.SeedVariant
		size    int
	}{
		{"missing", runner.SeedMissingObject, 3000},
		{"wrongbytes", runner.SeedWrongBytes, 4000},
		{"oversized", runner.SeedOversized, 5000},
		{"short", runner.SeedShort, 6000},
	}
	plans := make([]seedPlan, 0, len(specs))
	for _, sp := range specs {
		body, err := cases.Generate("random:feedblob-seed-" + sp.name + ":" + strconv.Itoa(sp.size))
		if err != nil {
			panic("feedblob seed plan: " + err.Error())
		}
		plans = append(plans, seedPlan{
			name:    sp.name,
			variant: sp.variant,
			body:    body,
			digest:  digestOf(body),
		})
	}
	return plans
}

// validSeedByteLen is the adapter-seeded VALID blob's declared length —
// distinctive so its realized digest is findable in manifest.Seeds.
const validSeedByteLen = 7000

// TestFeedblobBlobsCorruptionRepair exercises every BlobSeed corruption
// variant (§2.4) plus the repair path: missing object, same-length wrong
// bytes, oversized and short stored objects must NOT be served as
// verified bytes (404/503 baseline); re-uploading the correct bytes
// repairs the object and GET serves them exactly (§6.2–§6.3, server
// §8.2/BlobTest prior art).
func TestFeedblobBlobsCorruptionRepair(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.blobs.corruption-repair",
		Category:   "blobs",
		ProfileRef: "contract/profile/public-profile.md §4 J11; §6.2–§6.3",
		Scenario: func(caseID string) runner.ScenarioSpec {
			seeds := make([]runner.BlobSeed, 0, len(seedPlans())+1)
			for _, p := range seedPlans() {
				seeds = append(seeds, runner.BlobSeed{
					RepoRole: "repo",
					Digest:   p.digest,
					Variant:  p.variant,
					ByteLen:  int64(len(p.body)),
				})
			}
			// A legitimately stored blob (adapter content, realized digest
			// reported in the manifest) as the healthy control.
			seeds = append(seeds, runner.BlobSeed{
				RepoRole: "repo",
				Variant:  runner.SeedValid,
				ByteLen:  validSeedByteLen,
			})
			return runner.ScenarioSpec{
				Accounts:  []runner.AccountSpec{{Role: "owner"}},
				Repos:     []runner.RepoSpec{{Ref: "repo", Org: "owner"}},
				BlobSeeds: seeds,
			}
		},
		Requires: []string{"blob_seeds"},
		Run: func(t *testing.T, s *cases.Session) {
			token := s.Login("owner")
			plans := seedPlans()

			// Baseline pins for corrupted stored states (server §8.2,
			// BlobController::show): missing object → 404; bytes failing
			// length/sha256 verification → 503. Contract: the client
			// tolerates any outcome that is NOT 200-with-unverified-bytes
			// (404 wait / other non-200 error) — asserted semantically below.
			pins := map[runner.SeedVariant]int{
				runner.SeedMissingObject: 404,
				runner.SeedWrongBytes:    503,
				runner.SeedOversized:     503,
				runner.SeedShort:         503,
			}
			for _, p := range plans {
				get := getBlob(t, s, token, "repo", p.digest)
				s.ExpectStatus(get, pins[p.variant], cases.AnyStatus(),
					"corrupt stored state ("+string(p.variant)+"): baseline pin; contract forbids serving unverified bytes as 200")
				served := get.Status == 200 &&
					digestOf(get.Body) == p.digest && int64(len(get.Body)) == int64(len(p.body))
				s.Assert(get.Step, "blob-verify",
					map[string]any{"served": "non-200-or-verified-bytes"},
					map[string]any{"status": get.Status, "sha256": digestOf(get.Body), "bytes": len(get.Body)},
					get.Status != 200 || served,
					"corrupt blob MUST NOT be served as verified bytes (§6.2)")
			}

			// Healthy control: the valid seed serves verified bytes —
			// realized digest/length come from the manifest (§2.4).
			var validDigest string
			var validLen int64
			for _, seed := range s.Manifest.Seeds {
				if seed.Kind == "blob_seed" && seed.ByteLength == validSeedByteLen {
					validDigest, validLen = seed.Digest, seed.ByteLength
				}
			}
			if validDigest == "" {
				t.Fatalf("feedblob %s: manifest missing valid blob_seed (byte_length %d)", s.ID, validSeedByteLen)
			}
			getV := getBlob(t, s, token, "repo", validDigest)
			s.WantStatusClass(getV, 200, "2xx")
			okV := digestOf(getV.Body) == validDigest && int64(len(getV.Body)) == validLen
			s.Assert(getV.Step, "bytes",
				map[string]any{"sha256": validDigest, "bytes": validLen},
				map[string]any{"sha256": digestOf(getV.Body), "bytes": len(getV.Body)},
				okV, "adapter-seeded valid blob serves verified bytes")
			assertXBlobSHA256(t, s, getV, validDigest)

			// Repair: re-upload the correct bytes at each corrupted
			// identity. The PUT path detects unverified/missing objects
			// and rewrites+reverifies them (server §8.1) → baseline 200
			// created:false; contract accepts 200|201.
			for _, p := range plans {
				put := putBlob(t, s, token, "repo", p.digest, intPtr(len(p.body)), p.body)
				s.ExpectStatus(put, 200, cases.StatusIn(200, 201),
					"repair PUT over "+string(p.variant)+" state → 200 replay (baseline)")
				get := getBlob(t, s, token, "repo", p.digest)
				s.WantStatusClass(get, 200, "2xx")
				assertBlobBytes(t, s, get, p.body,
					"repair restored exact bytes for "+string(p.variant)+" corruption")
				assertXBlobSHA256(t, s, get, p.digest)
			}
		},
	})
}

// TestFeedblobBlobsCrossRepo pins the §6.3 per-repo blob namespace:
// (repo_id, digest) is the storage identity — a digest uploaded under
// repo A is invisible (404) under sibling repo B until independently
// uploaded there; member read/upload allowances hold (§11.9); non-member
// access is 404 (§9).
func TestFeedblobBlobsCrossRepo(t *testing.T) {
	cases.Run(t, cases.Spec{
		ID:         "feedblob.blobs.cross-repo",
		Category:   "blobs",
		ProfileRef: "contract/profile/public-profile.md §4 J11; §6.3; §9; §11.9",
		Scenario: runner.ScenarioSpec{
			Accounts: []runner.AccountSpec{{Role: "owner"}, {Role: "member"}, {Role: "outsider"}},
			Orgs: []runner.OrgSpec{{
				Ref:  "team",
				Kind: "shared",
				Members: []runner.OrgMemberSpec{
					{Account: "owner", Role: "owner"},
					{Account: "member", Role: "member"},
				},
			}},
			Repos: []runner.RepoSpec{
				{Ref: "repoA", Org: "team"},
				{Ref: "repoB", Org: "team"},
			},
		},
		Run: func(t *testing.T, s *cases.Session) {
			ownerTok := s.Login("owner")
			memberTok := s.Login("member")
			outsiderTok := s.Login("outsider")

			body := s.Gen("random:feedblob-crossrepo:2048")
			digest := digestOf(body)

			// Upload under repo A only.
			putA := putBlob(t, s, ownerTok, "repoA", digest, intPtr(len(body)), body)
			s.ExpectStatus(putA, 201, cases.StatusIn(200, 201), "PUT under repo A")
			getA := getBlob(t, s, ownerTok, "repoA", digest)
			s.WantStatusClass(getA, 200, "2xx")
			assertBlobBytes(t, s, getA, body, "repo A serves its own blob")

			// Repo B MUST NOT see repo A's digest — per-repo namespace
			// (§6.3 REQUIRED: invisible → 404). Checked for owner AND
			// member (same org, different repo).
			for _, tok := range []struct {
				name string
				tok  string
			}{{"owner", ownerTok}, {"member", memberTok}} {
				getB := getBlob(t, s, tok.tok, "repoB", digest)
				s.ExpectStatus(getB, 404, cases.ExactStatus(404),
					"repo B must not expose repo A's digest (§6.3); observed via "+tok.name)
			}

			// Member allowances (§11.9 REQUIRED): member reads repo A's
			// blob and may upload blobs.
			getAMember := getBlob(t, s, memberTok, "repoA", digest)
			s.WantStatusClass(getAMember, 200, "2xx")
			assertBlobBytes(t, s, getAMember, body, "member reads repo A blob (§11.9)")

			// Non-member (outsider, different personal org) → 404 (§9
			// 404-vs-403 convention: cross-tenant is not-found).
			getOutsider := getBlob(t, s, outsiderTok, "repoA", digest)
			s.ExpectStatus(getOutsider, 404, cases.ExactStatus(404),
				"non-member blob access → 404 (§9 REQUIRED-404)")

			// Independent upload under repo B (member caller): same digest
			// is a DIFFERENT (repo_id, digest) identity → fresh 201, not a
			// conflict and not a dedup hit (§6.3, cross-repo dedup excluded).
			putB := putBlob(t, s, memberTok, "repoB", digest, intPtr(len(body)), body)
			s.ExpectStatus(putB, 201, cases.StatusIn(200, 201),
				"same digest under repo B is an independent object (§6.3)")
			getB2 := getBlob(t, s, memberTok, "repoB", digest)
			s.WantStatusClass(getB2, 200, "2xx")
			assertBlobBytes(t, s, getB2, body, "repo B serves its independently uploaded copy")

			// Repo A's copy is undisturbed by repo B's upload.
			getA2 := getBlob(t, s, ownerTok, "repoA", digest)
			s.WantStatusClass(getA2, 200, "2xx")
			assertBlobBytes(t, s, getA2, body, "repo A bytes unchanged by repo B upload")
		},
	})
}
