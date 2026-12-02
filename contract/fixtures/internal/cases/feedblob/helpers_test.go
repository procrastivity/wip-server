package feedblob

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// This file holds the feedblob-local wrappers the frozen Session API does
// not provide: blob PUT/GET path builders, whole-feed pagination, source
// group-id extraction, and the verified-bytes assertions (§6.1 vocabulary
// lives in cases.Session; these helpers only compose it).

// mustRepoPath resolves a repo role-ref to its API base path.
func mustRepoPath(t *testing.T, s *cases.Session, repoRef string) string {
	t.Helper()
	p, err := s.RepoPath(repoRef)
	if err != nil {
		t.Fatalf("feedblob %s: repo path %q: %v", s.ID, repoRef, err)
	}
	return p
}

// putBlob issues PUT {repo}/blobs/{digest}?length=N with a raw
// application/octet-stream body (§4 J11). declared==nil omits the length
// parameter entirely (the "required" rejection probe). Status is NOT
// asserted — blob cases pin baseline codes themselves.
func putBlob(t *testing.T, s *cases.Session, bearer, repoRef, digest string, declared *int, body []byte) *runner.Result {
	t.Helper()
	path := mustRepoPath(t, s, repoRef) + "/blobs/" + digest
	if declared != nil {
		path += "?length=" + strconv.Itoa(*declared)
	}
	return s.Raw(http.MethodPut, path, bearer, body, "application/octet-stream")
}

// getBlob issues GET {repo}/blobs/{digest}.
func getBlob(t *testing.T, s *cases.Session, bearer, repoRef, digest string) *runner.Result {
	t.Helper()
	return s.Raw(http.MethodGet, mustRepoPath(t, s, repoRef)+"/blobs/"+digest, bearer, nil, "")
}

// intPtr returns *n for the optional declared-length parameter.
func intPtr(n int) *int { return &n }

// digestOf is the 64-hex lowercase sha256 a blob path segment must carry
// (§4 J11; the client validates the same shape before URL placement).
func digestOf(body []byte) string { return runner.SHA256Hex(body) }

// groupIDOf extracts the upload-envelope group_id a source document will
// carry: the first action's Event.ID (the same value UploadChanges puts in
// "group_id", session.go sourceEnvelope probe).
func groupIDOf(t *testing.T, src []byte) string {
	t.Helper()
	var probe struct {
		Actions []struct {
			Event struct {
				ID string `json:"ID"`
			} `json:"Event"`
		} `json:"Actions"`
	}
	if err := json.Unmarshal(src, &probe); err != nil || len(probe.Actions) == 0 || probe.Actions[0].Event.ID == "" {
		t.Fatalf("feedblob: cannot probe group_id of source fixture: %v", err)
	}
	return probe.Actions[0].Event.ID
}

// downloadAll pages GET {repo}/changes?after=cursor to exhaustion,
// asserting the §4 J10/§6.6 feed invariants on EVERY page (status 2xx,
// AssertFeedContiguous). Page-size agnostic: works for any server-chosen
// page size. Returns the flattened change list in feed order.
func downloadAll(t *testing.T, s *cases.Session, bearer, repoRef string) []cases.FeedChange {
	t.Helper()
	var out []cases.FeedChange
	var after int64
	for i := 0; i < 1000; i++ {
		page := s.DownloadChanges(bearer, repoRef, after)
		s.WantStatusClass(page.Result, 200, "2xx")
		s.AssertFeedContiguous(page)
		out = append(out, page.Changes...)
		if len(page.Changes) == 0 {
			return out
		}
		after = page.Cursor
	}
	t.Fatalf("feedblob %s: download feed on %q did not terminate after 1000 pages", s.ID, repoRef)
	return nil
}

// assertBlobBytes verifies a 200 blob GET body is byte-identical to the
// uploaded payload (§6.2–§6.3 durable-byte invariant). Compares sha256 +
// length — never the JSON envelope.
func assertBlobBytes(t *testing.T, s *cases.Session, res *runner.Result, want []byte, note string) {
	t.Helper()
	if res == nil || res.Step == 0 || res.Err != nil {
		t.Fatalf("feedblob %s: blob-bytes assert without a recorded exchange", s.ID)
	}
	got := res.Body
	ok := len(got) == len(want) && digestOf(got) == digestOf(want)
	s.Assert(res.Step, "bytes",
		map[string]any{"sha256": digestOf(want), "bytes": len(want)},
		map[string]any{"sha256": digestOf(got), "bytes": len(got)},
		ok, note)
}

// assertXBlobSHA256 checks the optional X-Blob-SHA256 response header
// (§4 J11): REQUIRED to equal the digest WHEN PRESENT (baseline always
// sends it — B). Absent is contract-legal → divergence vs the baseline
// pin; a wrong value is a hard fail (the client hard-errors on it,
// client §0.2).
func assertXBlobSHA256(t *testing.T, s *cases.Session, res *runner.Result, digest string) {
	t.Helper()
	if res == nil || res.Step == 0 {
		t.Fatalf("feedblob %s: X-Blob-SHA256 assert without a recorded exchange", s.ID)
	}
	got := res.Header.Get("X-Blob-SHA256")
	observed := any(got)
	if got == "" {
		observed = "<absent>"
	}
	inContract := got == "" || got == digest
	s.AssertContract(res.Step, "header",
		digest, observed, observed, inContract,
		"X-Blob-SHA256 equals the blob digest when present (§4 J11)")
}

// groupCounts returns group_id → occurrence count in a feed slice — the
// atomicity/dedup check input (§6.4, §5.1).
func groupCounts(feed []cases.FeedChange) map[string]int {
	out := map[string]int{}
	for _, ch := range feed {
		out[ch.GroupID]++
	}
	return out
}

// feedSequences returns the feed's sequence column in order.
func feedSequences(feed []cases.FeedChange) []int64 {
	out := make([]int64, len(feed))
	for i, ch := range feed {
		out[i] = ch.Sequence
	}
	return out
}

// parallelFor runs fn(i) for i in [0,n) concurrently and waits.
func parallelFor(n int, fn func(i int)) {
	done := make(chan struct{})
	for i := 0; i < n; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			fn(i)
		}(i)
	}
	for i := 0; i < n; i++ {
		<-done
	}
}

// bytesChanged reports whether mutate produced different bytes (guards
// against a Replace no-op silently becoming an exact retry).
func bytesChanged(orig, mutated []byte) bool { return !bytes.Equal(orig, mutated) }
