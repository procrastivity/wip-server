package cases

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sha256HexForTest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func writeDataTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	v1 := filepath.Join(root, "v1")
	if err := os.MkdirAll(filepath.Join(v1, "source"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte(`{"hello":"world"}`)
	if err := os.WriteFile(filepath.Join(v1, "source", "a.json"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := `{"schema":"wip-fixture-data/v1","files":[{"path":"source/a.json","sha256":"` + sha256HexForTest(content) + `","media_type":"application/json"}]}`
	if err := os.WriteFile(filepath.Join(v1, "index.json"), []byte(idx), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestDataLoadVerifiesSHA256(t *testing.T) {
	root := writeDataTree(t)
	d, err := NewDataLoader(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Load("v1", "source/a.json")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(got) != `{"hello":"world"}` {
		t.Fatalf("unexpected content %q", got)
	}
	// "1" normalizes to "v1".
	if _, err := d.Load("1", "source/a.json"); err != nil {
		t.Fatalf("version normalization failed: %v", err)
	}
}

func TestDataLoadMissingFile(t *testing.T) {
	root := writeDataTree(t)
	d, _ := NewDataLoader(root)
	if _, err := d.Load("v1", "source/nope.json"); err == nil {
		t.Fatalf("expected missing-file error")
	}
}

func TestDataLoadSHA256Mismatch(t *testing.T) {
	root := writeDataTree(t)
	// Corrupt the file after indexing.
	if err := os.WriteFile(filepath.Join(root, "v1", "source", "a.json"), []byte(`{"hello":"tampered"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	d, _ := NewDataLoader(root)
	if _, err := d.Load("v1", "source/a.json"); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected sha256 mismatch, got %v", err)
	}
}

func TestGenerateDeterministic(t *testing.T) {
	z1, err := Generate("zero-filled:16")
	if err != nil || len(z1) != 16 {
		t.Fatalf("zero-filled: %v len %d", err, len(z1))
	}
	for _, b := range z1 {
		if b != 0 {
			t.Fatalf("zero-filled produced nonzero byte")
		}
	}
	a, _ := Generate("sha256-chain:100")
	b, _ := Generate("sha256-chain:100")
	if string(a) != string(b) {
		t.Fatalf("sha256-chain not deterministic")
	}
	r1, _ := Generate("random:seed-a:64")
	r2, _ := Generate("random:seed-a:64")
	r3, _ := Generate("random:seed-b:64")
	if string(r1) != string(r2) {
		t.Fatalf("random generator not deterministic for same seed")
	}
	if string(r1) == string(r3) {
		t.Fatalf("random generator ignores seed")
	}
	if _, err := Generate("bogus:1"); err == nil {
		t.Fatalf("expected unknown-generator error")
	}
}
