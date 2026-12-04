package server

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/procrastivity/wip-sync/shared"
	"go.laravel.com/db"
)

func TestInitializePersistsIdentitySettingsAndRejectsOverwrite(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	initial := defaultSettings()
	initial.ListenPort = 18991
	initial.ExternalHost = "127.0.0.1:18991"
	initial.TrustedProxies = []string{"10.89.0.0/24"}

	if err := initialize(context.Background(), stateDir, initial); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(stateDir, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode = %04o, want 0600", info.Mode().Perm())
	}

	assembly, err := shared.OpenSQLite(filepath.Join(stateDir, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	ctx := assembly.Context(context.Background())
	firstID, ok, err := shared.MetadataGet(ctx, runtimeIDKey)
	if err != nil || !ok || !validRuntimeID(firstID) {
		t.Fatalf("first runtime ID = %q, %v, %v", firstID, ok, err)
	}
	encoded, ok, err := shared.MetadataGet(ctx, runtimeSettingsKey)
	if err != nil || !ok {
		t.Fatalf("settings metadata = %v, %v", ok, err)
	}
	stored, err := decodeSettings(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ListenPort != 18991 || len(stored.TrustedProxies) != 1 {
		t.Fatalf("stored settings = %+v", stored)
	}
	if err := assembly.Close(); err != nil {
		t.Fatal(err)
	}

	if err := initialize(context.Background(), stateDir, initial); err == nil || !strings.Contains(err.Error(), "refuses to overwrite") {
		t.Fatalf("second initialize error = %v, want overwrite refusal", err)
	}
	assembly, err = shared.OpenSQLite(filepath.Join(stateDir, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	secondID, _, err := shared.MetadataGet(assembly.Context(context.Background()), runtimeIDKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := assembly.Close(); err != nil {
		t.Fatal(err)
	}
	if secondID != firstID {
		t.Fatalf("identity changed after refused initialization: %q then %q", firstID, secondID)
	}
}

func TestServeRejectsAbsentStateWithoutCreatingDatabase(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	err := serve(context.Background(), stateDir)
	if err == nil || !strings.Contains(err.Error(), "ownership lock is missing") {
		t.Fatalf("serve error = %v, want missing ownership lock", err)
	}
	entries, readErr := os.ReadDir(stateDir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("serve mutated absent state: %v", entries)
	}
}

func TestServeRejectsIncompatibleSchemaBeforeListening(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	initial := defaultSettings()
	if err := initialize(context.Background(), stateDir, initial); err != nil {
		t.Fatal(err)
	}
	assembly, err := shared.OpenSQLite(filepath.Join(stateDir, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	ctx := assembly.Context(context.Background())
	if err := shared.MetadataSet(ctx, schemaVersionKey, "999"); err != nil {
		t.Fatal(err)
	}
	if err := assembly.Close(); err != nil {
		t.Fatal(err)
	}

	err = serve(context.Background(), stateDir)
	if err == nil || !strings.Contains(err.Error(), "incompatible") {
		t.Fatalf("serve error = %v, want incompatible schema refusal", err)
	}
}

func TestValidateSettingsAcceptsDirectHTTPAndRejectsBadProxy(t *testing.T) {
	s := defaultSettings()
	s.ExternalScheme = "http"
	s.ExternalHost = "wip-server.example.com"
	if err := validateSettings(s); err != nil {
		t.Fatalf("direct HTTP authority validation error = %v", err)
	}

	s.TrustedProxies = []string{"not-a-cidr"}
	if err := validateSettings(s); err == nil || !strings.Contains(err.Error(), "trusted proxy") {
		t.Fatalf("bad proxy validation error = %v", err)
	}
}

func TestOperatorShutdownPreservesReplacementPath(t *testing.T) {
	// Keep the path within the Unix socket address limit even with a long TMPDIR.
	stateDir, err := os.MkdirTemp("", "op-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	assembly, err := shared.OpenSQLite(filepath.Join(stateDir, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer assembly.Close()
	operator, err := startOperatorSocket(stateDir, "review-instance", &shared.Foundation{Assembly: assembly})
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	path := filepath.Join(stateDir, operatorSocketFile)
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	const replacement = "not the operator socket"
	if err := os.WriteFile(path, []byte(replacement), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := operator.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != replacement {
		t.Fatalf("shutdown changed replacement path: %q, %v", got, err)
	}
}

func TestOfflineUpgradePreservesPopulatedStateAndRefusesActiveOwner(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	if err := initialize(context.Background(), state, defaultSettings()); err != nil {
		t.Fatal(err)
	}
	a, err := shared.OpenSQLiteExisting(filepath.Join(state, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	ctx := a.Context(context.Background())
	id, _, err := loadRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := &shared.Foundation{Assembly: a}
	user, err := f.ProvisionAccount(ctx, "Retained", "retained@example.test", "disposable test password")
	if err != nil {
		t.Fatal(err)
	}
	// Model the actual pre-exchange schema. Real old executables are exercised
	// separately by qualify-upgrade.py; this regression needs no sibling repo.
	if _, err := db.From(ctx).Unprepared(ctx, `drop table repo_changes; drop table publisher_registrations;
delete from migrations where migration = '0004_01_01_000000_create_exchange';`); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	lock, err := acquireOwnership(filepath.Join(state, lockFile), false)
	if err != nil {
		t.Fatal(err)
	}
	code := Run([]string{"upgrade", "--state-dir", state}, &out, &diagnostic)
	_ = lock.Close()
	if code == 0 || !strings.Contains(diagnostic.String(), "another wip-server process") {
		t.Fatalf("active owner upgrade: code=%d diagnostic=%s", code, &diagnostic)
	}
	for _, want := range []int{1, 0} {
		out.Reset()
		diagnostic.Reset()
		if code := Run([]string{"upgrade", "--state-dir", state}, &out, &diagnostic); code != 0 {
			t.Fatalf("upgrade failed: %s", &diagnostic)
		}
		var result struct {
			Applied int    `json:"migrations_applied"`
			ID      string `json:"runtime_id"`
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Applied != want || result.ID != id {
			t.Fatalf("upgrade result %s, error=%v", &out, err)
		}
	}
	a, err = shared.OpenSQLiteExisting(filepath.Join(state, databaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx = a.Context(context.Background())
	f = &shared.Foundation{Assembly: a}
	retained, err := f.LoadAccountByEmail(ctx, "retained@example.test")
	if err != nil || retained.ID != user.ID {
		t.Fatalf("retained account: %+v, %v", retained, err)
	}
	if err := validateOpenState(ctx); err != nil {
		t.Fatal(err)
	}
}
