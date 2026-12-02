package authlifecycle

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/cases"
	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// postChanges uploads change envelopes with an EXPLICIT installation_id.
// s.UploadChanges resolves the installation from s.pairings[repoRef] —
// one pairing per repo — which is insufficient when a case tracks
// origins owned by different accounts on the same repo (origin
// revocation, member allowances). This mirrors UploadChanges' envelope
// construction (profile §4/§11 wire shape) with the installation passed
// by the caller.
//
// Source fixtures: "source/minimal.src.json" pins literal group/repo/
// subject ULIDs (use for idempotent-replay probes — identical bytes);
// "source/minimal-uniq.src.json" carries {{group_id}}/{{source_repo_id}}/
// {{subject}} placeholders that s.SourceDocument fills with fresh ULIDs
// per call (use for distinct uploads).
func postChanges(t *testing.T, s *cases.Session, bearer, repoRef, installationID string, sources ...[]byte) *runner.Result {
	t.Helper()
	path, err := s.RepoPath(repoRef)
	if err != nil {
		t.Fatalf("cases %s: postChanges %s: %v", s.ID, repoRef, err)
	}
	changes := make([]map[string]any, 0, len(sources))
	for i, src := range sources {
		var env struct {
			Host    string `json:"Host"`
			Actions []struct {
				Event struct {
					ID          string `json:"ID"`
					Causation   string `json:"Causation"`
					Correlation string `json:"Correlation"`
					Repo        string `json:"Repo"`
				} `json:"Event"`
			} `json:"Actions"`
		}
		if err := json.Unmarshal(src, &env); err != nil {
			t.Fatalf("cases %s: postChanges source %d invalid JSON: %v", s.ID, i, err)
		}
		if len(env.Actions) == 0 {
			t.Fatalf("cases %s: postChanges source %d has no actions", s.ID, i)
		}
		first := env.Actions[0].Event
		if env.Host != installationID {
			t.Fatalf("cases %s: postChanges source %d Host %q != installation %q", s.ID, i, env.Host, installationID)
		}
		if first.ID == "" || first.Repo == "" || first.Correlation != first.ID || first.Causation != first.ID {
			t.Fatalf("cases %s: postChanges source %d fails first-action identity checks", s.ID, i)
		}
		changes = append(changes, map[string]any{
			"version":         1,
			"installation_id": installationID,
			"group_id":        first.ID,
			"source_repo_id":  first.Repo,
			"source":          string(src),
		})
	}
	return s.JSON("POST", fmt.Sprintf("%s/changes", path), bearer, map[string]any{"changes": changes})
}
