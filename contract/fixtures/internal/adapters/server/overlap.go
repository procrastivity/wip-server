package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

//go:embed probe.go.txt
var probeSource []byte

//go:embed query.go.txt
var querySource []byte

func (s *state) overlay(ctx context.Context, path string) (string, error) {
	app := filepath.Join(path, "internal/server/app.go")
	raw, err := os.ReadFile(app)
	if err != nil {
		return "", err
	}
	from := "foundationHandler := shared.NewFoundationHandler(&shared.Foundation{Assembly: assembly})"
	to := "foundationHandler := conformanceHandler(shared.NewFoundationHandler(&shared.Foundation{Assembly: assembly}), assembly)"
	if strings.Count(string(raw), from) != 1 {
		return "", fmt.Errorf("overlap overlay: expected exactly one current handler construction")
	}
	modified := []byte(strings.Replace(string(raw), from, to, 1))
	s.probe = filepath.Join(s.root, "probe")
	if err := os.Mkdir(s.probe, 0700); err != nil {
		return "", err
	}
	appCopy, extra := filepath.Join(s.root, "app.go"), filepath.Join(s.root, "probe.go")
	for file, data := range map[string][]byte{appCopy: modified, extra: probeSource} {
		if err := os.WriteFile(file, data, 0600); err != nil {
			return "", err
		}
	}
	locate := exec.CommandContext(ctx, "go", "list", "-f", "{{.Dir}}", "github.com/procrastivity/wip-sync/shared")
	locate.Dir = path
	out, err := locate.Output()
	if err != nil {
		return "", err
	}
	moduleCopy := filepath.Join(s.root, "wip-sync")
	if err := os.CopyFS(moduleCopy, os.DirFS(filepath.Dir(strings.TrimSpace(string(out))))); err != nil {
		return "", err
	}
	// Go forbids overlays below GOMODCACHE. Use an exact disposable copy of
	// the resolved dependency with a private modfile; never edit the cache.
	s.modfile = filepath.Join(s.root, "probe.mod")
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(path, name))
		if err != nil {
			return "", err
		}
		suffix := ".mod"
		if name == "go.sum" {
			suffix = ".sum"
		}
		if err := os.WriteFile(filepath.Join(s.root, "probe"+suffix), data, 0600); err != nil {
			return "", err
		}
	}
	edit := exec.CommandContext(ctx, "go", "mod", "edit", "-modfile", s.modfile, "-replace", "github.com/procrastivity/wip-sync="+moduleCopy)
	edit.Dir = path
	if out, err := edit.CombinedOutput(); err != nil {
		return "", fmt.Errorf("private probe modfile: %w: %s", err, out)
	}
	sharedDir := filepath.Join(moduleCopy, "shared")
	assembly := filepath.Join(sharedDir, "assembly.go")
	source, err := os.ReadFile(assembly)
	if err != nil {
		return "", err
	}
	anchor := "TimePrecision:  time.Second,"
	if strings.Count(string(source), anchor) != 1 {
		return "", fmt.Errorf("overlap overlay: expected one current assembly configuration")
	}
	assemblyCopy, query := filepath.Join(s.root, "assembly.go"), filepath.Join(s.root, "query.go")
	for file, data := range map[string][]byte{assemblyCopy: []byte(strings.Replace(string(source), anchor, anchor+"\n Listener: conformanceQuery,", 1)), query: querySource} {
		if err := os.WriteFile(file, data, 0600); err != nil {
			return "", err
		}
	}
	overlay, _ := json.Marshal(map[string]any{"Replace": map[string]string{app: appCopy, filepath.Join(path, "internal/server/conformance_probe.go"): extra, assembly: assemblyCopy, filepath.Join(sharedDir, "conformance_probe.go"): query}})
	file := filepath.Join(s.root, "overlay.json")
	return file, os.WriteFile(file, overlay, 0600)
}

func (*Adapter) ArmOverlap(t *runner.Target, writer, mode string) (*runner.Overlap, error) {
	s := t.Private.(*state)
	if s.probe == "" {
		return nil, fmt.Errorf("overlap_probe must be enabled on disposable Server target")
	}
	if err := os.WriteFile(filepath.Join(s.probe, writer+".hold"), []byte(mode), 0600); err != nil {
		return nil, err
	}
	o := &runner.Overlap{Directory: s.probe, Writer: writer}
	o.Blocking = func(ctx context.Context, peers []string) (any, error) {
		var baseline, current sql.DBStats
		data, err := os.ReadFile(filepath.Join(s.probe, writer+".held"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &baseline); err != nil {
			return nil, err
		}
		err = runner.PollOverlap(ctx, func() (bool, error) {
			data, err := os.ReadFile(filepath.Join(s.probe, "stats"))
			if err != nil {
				return false, err
			}
			if err := json.Unmarshal(data, &current); err != nil {
				return false, err
			}
			return current.MaxOpenConnections == 1 && current.InUse == 1 && current.WaitCount-baseline.WaitCount == int64(len(peers)), nil
		})
		return map[string]any{"boundary": "SQLite single-connection pool (not simultaneous SQLite transactions)", "wait_count_before": baseline.WaitCount, "wait_count_held": current.WaitCount, "peers": peers}, err
	}
	return o, nil
}

func probeHash() string {
	return fmt.Sprintf("%x", sha256.Sum256(append(append([]byte{}, probeSource...), querySource...)))
}
