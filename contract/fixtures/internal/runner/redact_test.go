package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// §5.4: non-secret bytes must survive redaction wire-identically.
func TestRedactBodyPreservesNonSecretBytes(t *testing.T) {
	sec := NewSecrets()
	body := []byte(`{"email":"a@b.c","password":"hunter2-hunter2","name":"keep me"}`)
	out, projection := sec.redactBody(body, "application/json")
	if projection {
		t.Fatalf("unexpected redaction projection for verbatim-substitutable secret")
	}
	if bytes.Contains(out, []byte("hunter2-hunter2")) {
		t.Fatalf("secret survived redaction: %s", out)
	}
	if !bytes.Contains(out, []byte(`"<redacted:password>"`)) {
		t.Fatalf("missing redaction marker: %s", out)
	}
	// Every non-secret byte is preserved.
	want := `{"email":"a@b.c","password":"<redacted:password>","name":"keep me"}`
	if string(out) != want {
		t.Fatalf("redacted body mismatch:\n got %s\nwant %s", out, want)
	}
}

// §5.4: denylist discovery walks nested structures and arrays.
func TestRedactBodyDenylistDiscovery(t *testing.T) {
	sec := NewSecrets()
	body := []byte(`{"outer":{"token":"tok-abcdef123456"},"list":[{"password":"pw-12345678"}]}`)
	out, _ := sec.redactBody(body, "application/json")
	if bytes.Contains(out, []byte("tok-abcdef123456")) || bytes.Contains(out, []byte("pw-12345678")) {
		t.Fatalf("denylist secret survived: %s", out)
	}
	if !bytes.Contains(out, []byte("<redacted:token>")) || !bytes.Contains(out, []byte("<redacted:password>")) {
		t.Fatalf("missing markers: %s", out)
	}
}

// §5.4: a denylisted value that cannot be substituted verbatim (JSON
// escaping differs) forces the parsed-redacted projection — a recorded
// fidelity caveat, never silent.
func TestRedactBodyProjectionOnEscapedSecret(t *testing.T) {
	sec := NewSecrets()
	// The wire bytes contain \" escapes; the decoded value does not appear
	// verbatim, so substitution is impossible and projection must engage.
	body := []byte(`{"password":"a\"b-c-d-e-f"}`)
	out, projection := sec.redactBody(body, "application/json")
	if !projection {
		t.Fatalf("expected redaction projection for escaped secret, got %s", out)
	}
	if bytes.Contains(out, []byte("a\"b")) || bytes.Contains(out, []byte(`a\"b`)) {
		t.Fatalf("secret survived projection: %s", out)
	}
}

// §5.4: non-JSON bodies get substitution only — no parsing, no projection.
func TestRedactBodyNonJSON(t *testing.T) {
	sec := NewSecrets()
	sec.Add("blobsecretvalue", "<redacted:blob>")
	body := []byte("prefix blobsecretvalue suffix")
	out, projection := sec.redactBody(body, "application/octet-stream")
	if projection {
		t.Fatalf("non-JSON body must not project")
	}
	if string(out) != "prefix <redacted:blob> suffix" {
		t.Fatalf("unexpected substitution: %q", out)
	}
}

// §5.4: overlapping secrets substitute longest-first — the longer secret
// must win so no partial-secret remnant survives.
func TestSecretsSubstituteLongestFirst(t *testing.T) {
	sec := NewSecrets()
	sec.Add("alpha-beta-gamma", "<r:s>")
	sec.Add("alpha-beta-gamma-delta", "<r:l>")
	body := []byte("x alpha-beta-gamma-delta and alpha-beta-gamma y")
	out := string(sec.substitute(body))
	if strings.Contains(out, "alpha-beta-gamma") {
		t.Fatalf("secret survived substitution: %q", out)
	}
	if out != "x <r:l> and <r:s> y" {
		t.Fatalf("unexpected substitution order: %q", out)
	}
}

// §5.4 self-check: a planted secret anywhere under the run dir —
// captures/ included — invalidates the run.
func TestSecretScanDetectsPlantedSecret(t *testing.T) {
	dir := t.TempDir()
	sec := NewSecrets()
	sec.Add("planted-secret-value-123", "<redacted:test>")
	rec, err := NewRecorder(dir, sec)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	// Plant the raw secret inside captures/ — the scan must still find it.
	if err := os.WriteFile(filepath.Join(dir, "captures", "cap-1-req.bin"),
		[]byte("leak: planted-secret-value-123"), 0o644); err != nil {
		t.Fatalf("plant: %v", err)
	}
	if !rec.secretScan() {
		t.Fatalf("secretScan missed a planted secret under captures/")
	}
}

// The scan must not fire on clean evidence.
func TestSecretScanClean(t *testing.T) {
	dir := t.TempDir()
	sec := NewSecrets()
	sec.Add("real-secret-value-456", "<redacted:test>")
	rec, err := NewRecorder(dir, sec)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cases", "c.json"),
		[]byte(`{"redacted":"<redacted:test>"}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if rec.secretScan() {
		t.Fatalf("secretScan false positive on clean evidence")
	}
}

// §6.3 verdict precedence.
func TestComputeVerdictPrecedence(t *testing.T) {
	cases := []CaseSummary{
		{ID: "a", Result: ResultPass},
		{ID: "b", Result: ResultDivergence},
	}
	if v := ComputeVerdict(cases, nil, false); v != RunDivergent {
		t.Fatalf("divergence-only run: got %s want DIVERGENT", v)
	}
	cases = append(cases, CaseSummary{ID: "c", Result: ResultFail})
	if v := ComputeVerdict(cases, nil, false); v != RunFail {
		t.Fatalf("fail+divergence: got %s want FAIL", v)
	}
	cases[2].Result = ResultError
	if v := ComputeVerdict(cases, nil, false); v != RunDivergent {
		t.Fatalf("error+divergence: got %s want DIVERGENT", v)
	}
	cases[1].Result = ResultPass
	if v := ComputeVerdict(cases, nil, false); v != RunIncomplete {
		t.Fatalf("error-only: got %s want INCOMPLETE", v)
	}
	if v := ComputeVerdict(cases[:1], nil, true); v != RunFail {
		t.Fatalf("leak: got %s want FAIL", v)
	}
	if v := ComputeVerdict([]CaseSummary{{Result: ResultPass}}, nil, false); v != RunPass {
		t.Fatalf("clean: got %s want PASS", v)
	}
}
