package runner

import "fmt"

// registry holds the Adapter implementations keyed by the descriptor's
// adapter: field (§2.3). Adapter packages self-register from init(); the
// internal/adapters aggregator package blank-imports them.
var registry = map[string]Adapter{}

// RegisterAdapter installs an adapter implementation. Called from adapter
// package init functions; not safe for concurrent use with lookups, which
// only happen after all init() functions have run.
func RegisterAdapter(a Adapter) {
	registry[a.Name()] = a
}

// AdapterFor resolves a descriptor's adapter: field to its implementation.
func AdapterFor(name string) (Adapter, error) {
	a, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("no adapter registered for %q", name)
	}
	return a, nil
}
