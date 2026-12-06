// Package adapters aggregates the registered target adapters. Blank imports
// populate runner's registry via each adapter's init() (§2.3). The
// wip-server adapter registers here when wip-server-foundation lands.
package adapters

import (
	_ "github.com/procrastivity/wip-server/contract/fixtures/internal/adapters/cloud"
	_ "github.com/procrastivity/wip-server/contract/fixtures/internal/adapters/server"
)
