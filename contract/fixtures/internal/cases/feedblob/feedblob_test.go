// Package feedblob implements the step-05 atomic source-feed and
// verified-blob conformance cases (wip-server-contract matter,
// workplan-shared-api-fixtures.md step-05):
//
//   - J9/J10 exchange: changes upload/download round-trip, feed
//     contiguity across pages, atomic batch publication (no partial
//     batches, no cursor gaps), exact/conflicting (installation_id,
//     group_id) retries, concurrent uploads (profile §4 J9–J10, §5.1–§5.2,
//     §6.4–§6.7; server §7 prior art).
//   - J11 blobs: PUT/GET round-trip, the exact 32 MiB acceptance
//     boundary, short/long/wrong-digest and declared-length rejects,
//     duplicate/concurrent uploads, adapter-seeded corruption
//     (missing/same-length/oversized/short), repair, per-repo digest
//     namespace, and invalid-writes-cannot-clobber (profile §4 J11,
//     §5.1–§5.2, §6.1–§6.3, §11.9; server §8 prior art).
//
// Run:
//
//	cd contract/fixtures
//	WIP_CONFORMANCE_TARGET=cloud-baseline \
//	  /tmp/wip-exchange-env.sh go test -count=1 ./internal/cases/feedblob/ -v
package feedblob

import (
	"os"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
)

func TestMain(m *testing.M) { os.Exit(cases.Main(m)) }
