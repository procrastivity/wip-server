package server

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/procrastivity/wip-sync/shared"
	"go.laravel.com/db"
)

// Upgrade is deliberately offline. Serve never applies pending migrations.
func runUpgrade(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	state := flags.String("state-dir", "", "existing private state directory; take a stopped backup before upgrading")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	stateDir, err := resolveStateDir(*state)
	if err != nil {
		return err
	}
	if err := requirePrivateDir(stateDir); err != nil {
		return err
	}
	lock, err := acquireOwnership(filepath.Join(stateDir, lockFile), false)
	if err != nil {
		return err
	}
	defer lock.Close()
	info, err := os.Stat(filepath.Join(stateDir, databaseFile))
	if err != nil {
		return fmt.Errorf("existing state database is unavailable: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("state database is empty or not a regular file")
	}
	a, err := shared.OpenSQLiteExisting(filepath.Join(stateDir, databaseFile))
	if err != nil {
		return err
	}
	defer a.Close()
	ctx := a.Context(context.Background())
	if err := validateRuntimeState(ctx); err != nil {
		return err
	}
	id, _, err := loadRuntime(ctx)
	if err != nil {
		return err
	}
	// An absent pre-operator sidecar can be added after success; an existing
	// mismatched or unsafe sidecar must be rejected before schema mutation.
	stored, err := readInstanceIdentity(stateDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && stored != id {
		return errors.New("instance identity file does not match state runtime identity")
	}
	rows, err := db.From(ctx).QueryContext(ctx, "select migration from migrations order by migration")
	if err != nil {
		return fmt.Errorf("inspect existing migration lineage: %w", err)
	}
	count := 0
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		if count >= len(shared.Migrations) || name != shared.Migrations[count].Name {
			_ = rows.Close()
			return errors.New("state migration lineage is not a supported prefix; refusing upgrade")
		}
		count++
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	if count == 0 {
		return errors.New("state has no recorded runtime migration; refusing upgrade")
	}
	ran, err := a.Migrate(ctx)
	if err != nil {
		return fmt.Errorf("upgrade stopped after %d completed migrations; keep ingress off and recover from the stopped backup (earlier migrations may remain applied): %w", ran, err)
	}
	if err := validateOpenState(ctx); err != nil {
		return fmt.Errorf("validate upgraded state; keep ingress off: %w", err)
	}
	if err := validateInstanceIdentity(stateDir, id); err != nil {
		return err
	}
	if err := a.Close(); err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(map[string]any{"upgraded": true, "migrations_applied": ran, "runtime_id": id})
}
