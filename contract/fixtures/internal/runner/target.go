package runner

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// TargetSchemaV1 is the only descriptor schema this loader accepts (§1.2).
const TargetSchemaV1 = "wip-conformance/target/v1"

// descriptor is the strict YAML shape of a target descriptor (§1.2).
// Unknown fields are rejected so typos cannot silently disable safety rails.
type descriptor struct {
	Schema        string         `yaml:"schema"`
	Name          string         `yaml:"name"`
	Adapter       string         `yaml:"adapter"`
	Harness       string         `yaml:"harness"`
	AllowRemote   bool           `yaml:"allow_remote"`
	AdapterConfig map[string]any `yaml:"adapter_config"`
	// Client is the stage-3 seam (§1.5): a client-harness descriptor
	// section consumed only by the client driver. Accepted now so the
	// schema does not change when that harness lands.
	Client map[string]any `yaml:"client"`
}

// ModuleRoot returns the contract/fixtures module root. It resolves the
// go.mod that declares this module, walking up from the working directory
// first (go test runs with the package dir as cwd) and falling back to the
// compile-time source path.
func ModuleRoot() (string, error) {
	if root, err := findModuleRootFromDir(mustGetwd()); err == nil {
		return root, nil
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("cannot locate fixtures module root")
	}
	// internal/runner/target.go → module root is two levels up.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")), nil
}

func mustGetwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

func findModuleRootFromDir(start string) (string, error) {
	dir := start
	for {
		candidate := filepath.Join(dir, "go.mod")
		if data, err := os.ReadFile(candidate); err == nil {
			if bytes.Contains(data, []byte("wip-server/contract/fixtures")) {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod for wip-server/contract/fixtures not found above %s", start)
		}
		dir = parent
	}
}

// LoadTarget resolves a --target value: a bare name resolves to
// targets/<name>.yaml under the module root; anything else is used as a
// path verbatim (§1.2).
func LoadTarget(nameOrPath string) (*TargetConfig, error) {
	path := nameOrPath
	if !strings.ContainsAny(nameOrPath, `/\`) && !strings.HasSuffix(nameOrPath, ".yaml") && !strings.HasSuffix(nameOrPath, ".yml") {
		root, err := ModuleRoot()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(root, "targets", nameOrPath+".yaml")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("target descriptor %s: %w", path, err)
	}
	return ParseTarget(data)
}

// ParseTarget decodes and validates a target descriptor (§1.2).
func ParseTarget(data []byte) (*TargetConfig, error) {
	var d descriptor
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("target descriptor: %w", err)
	}
	if d.Schema != TargetSchemaV1 {
		return nil, fmt.Errorf("target descriptor: unsupported schema %q (want %q)", d.Schema, TargetSchemaV1)
	}
	if d.Name == "" {
		return nil, fmt.Errorf("target descriptor: name is required")
	}
	if d.Adapter == "" {
		return nil, fmt.Errorf("target descriptor: adapter is required")
	}
	switch d.Harness {
	case "", "api":
		// "api" is the only harness implemented in this step (§1.5).
	default:
		return nil, fmt.Errorf("target descriptor: unsupported harness %q (only \"api\" exists)", d.Harness)
	}
	cfg := &TargetConfig{
		Schema:        d.Schema,
		Name:          d.Name,
		Adapter:       d.Adapter,
		Harness:       d.Harness,
		AllowRemote:   d.AllowRemote,
		AdapterConfig: d.AdapterConfig,
	}
	if cfg.Harness == "" {
		cfg.Harness = "api"
	}
	return cfg, nil
}
