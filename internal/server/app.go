package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/procrastivity/wip-sync/shared"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func initialize(ctx context.Context, stateDir string, initial settings) error {
	if err := validateSettings(initial); err != nil {
		return err
	}
	if _, err := os.Stat(stateDir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return fmt.Errorf("create state directory: %w", err)
		}
		if err := os.Chmod(stateDir, 0o700); err != nil {
			return fmt.Errorf("make state directory owner-private: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("state directory is unavailable: %w", err)
	}
	if err := requirePrivateDir(stateDir); err != nil {
		return err
	}
	entries, err := directoryEntries(stateDir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("state directory is not empty; init refuses to overwrite existing state")
	}

	lock, err := acquireInitialOwnership(filepath.Join(stateDir, lockFile))
	if err != nil {
		return err
	}
	defer lock.Close()

	entries, err = directoryEntries(stateDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != lockFile {
			return errors.New("state directory changed during initialization; init refuses to overwrite existing state")
		}
	}

	databasePath := filepath.Join(stateDir, databaseFile)
	assembly, err := shared.OpenSQLite(databasePath)
	if err != nil {
		return err
	}
	assemblyOpen := true
	defer func() {
		if assemblyOpen {
			_ = assembly.Close()
		}
	}()

	dbctx := assembly.Context(ctx)
	if _, err := assembly.Migrate(dbctx); err != nil {
		return err
	}
	runtimeID, err := newRuntimeID()
	if err != nil {
		return err
	}
	encoded, err := encodeSettings(initial)
	if err != nil {
		return err
	}
	err = db.Transaction(dbctx, func(tx context.Context) error {
		for key, value := range map[string]string{
			runtimeIDKey:       runtimeID,
			schemaVersionKey:   schemaVersion,
			runtimeSettingsKey: encoded,
		} {
			if err := shared.MetadataSet(tx, key, value); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := validateOpenState(dbctx); err != nil {
		return err
	}
	if err := assembly.Close(); err != nil {
		return err
	}
	assemblyOpen = false
	if err := os.Chmod(databasePath, 0o600); err != nil {
		return fmt.Errorf("make state database owner-private: %w", err)
	}
	verification, err := shared.OpenSQLiteExisting(databasePath)
	if err != nil {
		return fmt.Errorf("reopen initialized state: %w", err)
	}
	verifyCtx := verification.Context(ctx)
	verifyErr := validateOpenState(verifyCtx)
	closeErr := verification.Close()
	if verifyErr != nil {
		return fmt.Errorf("reopened initialized state is invalid: %w", verifyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close reopened initialized state: %w", closeErr)
	}
	if err := writeInstanceIdentity(stateDir, runtimeID); err != nil {
		return err
	}

	out, _ := json.Marshal(map[string]any{
		"initialized": true,
		"state_dir":   stateDir,
		"runtime_id":  runtimeID,
		"listen":      initial.listenAddress(),
		"external":    initial.externalURL(),
	})
	fmt.Println(string(out))
	return nil
}

func validateOpenState(ctx context.Context) error {
	applied, err := shared.RequiredMigrationsApplied(ctx)
	if err != nil {
		return err
	}
	if !applied {
		return errors.New("state schema is incomplete: required shared migrations are not recorded")
	}
	return validateRuntimeState(ctx)
}

func validateRuntimeState(ctx context.Context) error {
	version, ok, err := shared.MetadataGet(ctx, schemaVersionKey)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("state schema version is missing")
	}
	if version != schemaVersion {
		return fmt.Errorf("state schema version %q is incompatible with supported version %q", version, schemaVersion)
	}
	id, ok, err := shared.MetadataGet(ctx, runtimeIDKey)
	if err != nil {
		return err
	}
	if !ok || !validRuntimeID(id) {
		return errors.New("state runtime identity is missing or invalid")
	}
	encoded, ok, err := shared.MetadataGet(ctx, runtimeSettingsKey)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("state runtime settings are missing")
	}
	_, err = decodeSettings(encoded)
	return err
}

func loadRuntime(ctx context.Context) (string, settings, error) {
	id, _, err := shared.MetadataGet(ctx, runtimeIDKey)
	if err != nil {
		return "", settings{}, err
	}
	encoded, _, err := shared.MetadataGet(ctx, runtimeSettingsKey)
	if err != nil {
		return "", settings{}, err
	}
	s, err := decodeSettings(encoded)
	return id, s, err
}

func serve(ctx context.Context, stateDir string) error {
	if err := requirePrivateDir(stateDir); err != nil {
		return err
	}
	lockPath := filepath.Join(stateDir, lockFile)
	if _, err := os.Stat(lockPath); err != nil {
		return fmt.Errorf("state ownership lock is missing; state is absent or incomplete: %w", err)
	}
	lock, err := acquireOwnership(lockPath, false)
	if err != nil {
		return err
	}
	defer lock.Close()

	databasePath := filepath.Join(stateDir, databaseFile)
	info, err := os.Stat(databasePath)
	if err != nil {
		return fmt.Errorf("state database is absent; run wip-server init first: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("state database is missing, empty, or not a regular file")
	}

	assembly, err := shared.OpenSQLiteExisting(databasePath)
	if err != nil {
		return err
	}
	dbctx := assembly.Context(ctx)
	if err := validateOpenState(dbctx); err != nil {
		_ = assembly.Close()
		return err
	}
	runtimeID, runtimeSettings, err := loadRuntime(dbctx)
	if err != nil {
		_ = assembly.Close()
		return err
	}
	if err := validateInstanceIdentity(stateDir, runtimeID); err != nil {
		_ = assembly.Close()
		return err
	}

	app, err := newHTTPApplication(stateDir, runtimeSettings, assembly, runtimeID)
	if err != nil {
		_ = assembly.Close()
		return fmt.Errorf("build HTTP application: %w", err)
	}
	foundation := &shared.Foundation{Assembly: assembly}
	operator, err := startOperatorSocket(stateDir, runtimeID, foundation)
	if err != nil {
		_ = app.Close()
		_ = assembly.Close()
		return fmt.Errorf("start owner-private operator transport: %w", err)
	}
	serveErr := app.Serve(ctx, runtimeSettings.listenAddress())
	operatorErr := operator.Close()
	closeErr := app.Close()
	assemblyErr := assembly.Close()
	return errors.Join(serveErr, operatorErr, closeErr, assemblyErr)
}

func newHTTPApplication(stateDir string, runtimeSettings settings, assembly *shared.Assembly, runtimeID string) (*laravel.App, error) {
	env := config.NewEnv(map[string]string{
		"APP_NAME":                "wip-server",
		"APP_ENV":                 "production",
		"APP_DEBUG":               "false",
		"APP_URL":                 runtimeSettings.externalURL(),
		"APP_BASE_PATH":           filepath.Join(stateDir, "framework"),
		"CACHE_STORE":             "memory",
		"SESSION_DRIVER":          "memory",
		"QUEUE_CONNECTION":        "sync",
		"OTEL_SDK_DISABLED":       "true",
		"SERVER_HOST":             runtimeSettings.ListenHost,
		"SERVER_PORT":             fmt.Sprintf("%d", runtimeSettings.ListenPort),
		"SERVER_SHUTDOWN_TIMEOUT": "10",
	})
	if err := env.Err(); err != nil {
		return nil, err
	}
	return laravel.New(laravel.Options{
		Env: env,
		Configure: func(cfg *config.Config, env *config.Env) {
			cfg.Filesystems.Disks = map[string]config.Disk{
				"local": config.LocalDisk{Root: "framework/private"},
			}
		},
		Routes: laravel.Routes{
			Bare: func(route *routing.Router, cfg *config.Config) {
				route.Get("/health", func(r *web.Request) *web.Response {
					return healthResponse(r, assembly, runtimeID)
				})
				foundationHandler := shared.NewFoundationHandler(&shared.Foundation{Assembly: assembly})
				// Blob receive owns its bounded raw stream. The framework's
				// default 2 MiB body limit would reject valid 32 MiB blobs.
				route.Handle("/api/organizations/{org}/repos/{repo}/blobs/{digest}", foundationHandler).
					Limits(web.Limits{Body: web.NoLimit, Uploads: web.NoLimit})
				// A single immutable source group may exceed the framework's
				// default body limit; batching targets are not source quotas.
				route.Handle("/api/organizations/{org}/repos/{repo}/changes", foundationHandler).
					Limits(web.Limits{Body: web.NoLimit, Uploads: web.NoLimit})
				for _, pattern := range []string{
					"/api/{path...}",
					"/sanctum/csrf-cookie",
					"/login",
					"/logout",
					"/user/confirm-password",
					"/tokens",
				} {
					route.Handle(pattern, foundationHandler)
				}
			},
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			m.Proxies = append([]string(nil), runtimeSettings.TrustedProxies...)
			m.Replace(middleware.TrustHosts{Hosts: []string{
				hostWithoutPort(runtimeSettings.ExternalHost),
				"127.0.0.1",
				"localhost",
			}})
		},
	})
}

func hostWithoutPort(authority string) string {
	if host, _, err := net.SplitHostPort(authority); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(strings.TrimPrefix(authority, "["), "[]")
}

func healthResponse(r *web.Request, assembly *shared.Assembly, runtimeID string) *web.Response {
	ctx := assembly.Context(r.Context())
	storedID, ok, err := shared.MetadataGet(ctx, runtimeIDKey)
	version, versionOK, versionErr := shared.MetadataGet(ctx, schemaVersionKey)
	ready := err == nil && versionErr == nil && ok && versionOK && storedID == runtimeID && version == schemaVersion
	status := http.StatusOK
	if !ready {
		status = http.StatusServiceUnavailable
	}
	payload := map[string]any{
		"ok":             ready,
		"runtime_id":     runtimeID,
		"schema_version": schemaVersion,
		"secure":         r.IsSecure(),
		"host":           r.Host,
		"time":           time.Now().UTC().Format(time.RFC3339),
		"capabilities": map[string]bool{
			"runtime_storage": true,
			"synchronization": true,
			"authentication":  true,
			"operator_socket": true,
		},
	}
	if !ready {
		payload["error"] = "runtime storage is not ready"
	}
	return web.JSON(payload).WithStatus(status)
}
