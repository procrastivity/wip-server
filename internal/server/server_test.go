package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/procrastivity/wip-sync/shared"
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
