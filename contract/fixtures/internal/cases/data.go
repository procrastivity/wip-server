package cases

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// DataLoader serves the versioned fixture data tree (§4.4):
//
//	data/v<N>/index.json   — {"schema":"wip-fixture-data/v1","files":[...]}
//	data/v<N>/<path>       — the fixture bytes
//
// File entries carry path, sha256, media_type, profile_ref, generator.
// Generator specs live behind the "gen:" path prefix so cases reference
// large deterministic payloads without committing megabytes.
type DataLoader struct {
	root     string
	mu       sync.Mutex
	versions map[string]map[string]dataIndexEntry // version → path → entry
}

type dataIndexEntry struct {
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	MediaType  string `json:"media_type"`
	ProfileRef string `json:"profile_ref"`
	Generator  string `json:"generator,omitempty"`
}

type dataIndexFile struct {
	Schema string           `json:"schema"`
	Files  []dataIndexEntry `json:"files"`
}

// NewDataLoader opens the data/ tree. The root may not exist yet for
// skeleton runs — Load reports a clear error per missing file.
func NewDataLoader(root string) (*DataLoader, error) {
	return &DataLoader{root: root, versions: map[string]map[string]dataIndexEntry{}}, nil
}

// versionDir normalizes "1"/"v1" to the on-disk "v1" directory name.
func versionDir(version string) string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

// index loads (once) the index.json for a data version.
func (d *DataLoader) index(version string) (map[string]dataIndexEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if m, ok := d.versions[version]; ok {
		return m, nil
	}
	m := map[string]dataIndexEntry{}
	idxPath := filepath.Join(d.root, versionDir(version), "index.json")
	raw, err := os.ReadFile(idxPath)
	if err != nil {
		return m, fmt.Errorf("data index %s: %w", idxPath, err)
	}
	var idx dataIndexFile
	if err := json.Unmarshal(raw, &idx); err != nil {
		return m, fmt.Errorf("data index %s: %w", idxPath, err)
	}
	if idx.Schema != "" && idx.Schema != "wip-fixture-data/v1" {
		return m, fmt.Errorf("data index %s: unsupported schema %q", idxPath, idx.Schema)
	}
	for _, f := range idx.Files {
		m[f.Path] = f
	}
	d.versions[version] = m
	return m, nil
}

// Load returns the fixture bytes for (version, path). path may be:
//
//	"source/foo.src.json"  — a committed file under data/v<N>/
//	"gen:zero-filled:1024" — a deterministic generator spec
//
// Committed files are sha256-verified against index.json when an entry
// exists (§4.4 integrity).
func (d *DataLoader) Load(version, path string) ([]byte, error) {
	if strings.HasPrefix(path, "gen:") {
		return Generate(path[len("gen:"):])
	}
	idx, err := d.index(version)
	if err != nil {
		return nil, err
	}
	filePath := filepath.Join(d.root, versionDir(version), filepath.FromSlash(path))
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("data %s/%s: %w", versionDir(version), path, err)
	}
	if entry, ok := idx[path]; ok && entry.SHA256 != "" {
		if sum := runnerSHA256(raw); sum != entry.SHA256 {
			return nil, fmt.Errorf("data %s/%s: sha256 mismatch (index %s, file %s)", versionDir(version), path, entry.SHA256, sum)
		}
	}
	return raw, nil
}

// MustLoad is Load for case bodies — failure is a fixture bug (t.Fatal).
func (d *DataLoader) MustLoad(t *testing.T, version, path string) []byte {
	t.Helper()
	raw, err := d.Load(version, path)
	if err != nil {
		t.Fatalf("data load %s/%s: %v", version, path, err)
	}
	return raw
}

// Generate produces deterministic bytes for a generator spec (§4.4):
//
//	zero-filled:N              — N zero bytes
//	sha256-chain:N             — chained sha256 blocks, N bytes
//	random:SEED:N              — sha256-counter stream keyed by SEED, N bytes
func Generate(spec string) ([]byte, error) {
	parts := strings.Split(spec, ":")
	if len(parts) < 2 {
		return nil, fmt.Errorf("bad generator spec %q", spec)
	}
	switch parts[0] {
	case "zero-filled":
		n, err := strconv.Atoi(parts[1])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("zero-filled: bad length %q", parts[1])
		}
		return make([]byte, n), nil
	case "sha256-chain":
		n, err := strconv.Atoi(parts[1])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("sha256-chain: bad length %q", parts[1])
		}
		return sha256Chain(n), nil
	case "random":
		if len(parts) != 3 {
			return nil, fmt.Errorf("random: want random:SEED:N, got %q", spec)
		}
		n, err := strconv.Atoi(parts[2])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("random: bad length %q", parts[2])
		}
		return seededBytes("wip-fixture-gen/random/"+parts[1], n), nil
	}
	return nil, fmt.Errorf("unknown generator %q", spec)
}

// sha256Chain produces N bytes of h_i = sha256(h_{i-1}), h_0 seeded.
func sha256Chain(n int) []byte {
	h := sha256.Sum256([]byte("wip-fixture-gen/sha256-chain/v1"))
	out := make([]byte, 0, n)
	for len(out) < n {
		h = sha256.Sum256(h[:])
		out = append(out, h[:]...)
	}
	return out[:n]
}

// seededBytes produces N deterministic bytes: sha256(seed||counter) blocks.
func seededBytes(seed string, n int) []byte {
	out := make([]byte, 0, n)
	for i := uint64(0); len(out) < n; i++ {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", seed, i)))
		out = append(out, sum[:]...)
	}
	return out[:n]
}

func runnerSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
