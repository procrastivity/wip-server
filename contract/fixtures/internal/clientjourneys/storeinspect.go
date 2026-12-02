package clientjourneys

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
)

// Read-only inspection of the client's cloned store (wip.db). Step-08
// asserts what sync/watch actually retained — durable inbox envelopes,
// cursors, exports, server-side origin registrations — by querying the
// SQLite file the client itself wrote. sqlite3 opens the database
// read-only; the acceptance rule ("credentials.json and wip.db are
// written only by the client itself, and we only READ them") is preserved:
// every query here is a SELECT and the file is never modified.
//
// The queries are constant strings composed only of integer literals —
// never user input — so no quoting is needed beyond the SQL itself.

// storeQuery runs `sqlite3 -readonly -json <db> <query>` and decodes the
// JSON row array. Returns nil for an empty result set.
func (c *Client) storeQuery(t testingT, query string) []map[string]any {
	t.Helper()
	db := c.StoreDB(t)
	if db == "" {
		t.Fatalf("clientjourneys: client %s has no store (wip.db) yet", c.name)
	}
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Fatalf("clientjourneys: store inspection needs sqlite3 on PATH: %v", err)
	}
	out, err := exec.Command(bin, "-readonly", "-json", db, query).CombinedOutput()
	if err != nil {
		t.Fatalf("clientjourneys: sqlite3 query %q on %s: %v\n%s", query, db, err, out)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return nil
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		t.Fatalf("clientjourneys: decode sqlite3 output for %q: %v\n%s", query, err, trimmed)
	}
	return rows
}

// inboxRow is one retained exchange_inbox row: the durable receipt of a
// downloaded feed change. Envelope is the client's own marshaled
// ExchangeChange — the exact bytes it will re-present to importers.
type inboxRow struct {
	Sequence int64
	Envelope string
	Applied  int64
}

// inbox returns the client's retained inbox rows in feed order.
func (c *Client) inbox(t testingT) []inboxRow {
	t.Helper()
	rows := c.storeQuery(t,
		`SELECT sequence, envelope, applied FROM exchange_inbox ORDER BY sequence`)
	out := make([]inboxRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, inboxRow{
			Sequence: int64(num(r["sequence"])),
			Envelope: str(r["envelope"]),
			Applied:  int64(num(r["applied"])),
		})
	}
	return out
}

// bindingCursor returns (repo, endpoint, cursor) for every retained
// exchange binding. Step-08 clients hold exactly one binding each.
func (c *Client) bindingCursor(t testingT) []map[string]any {
	t.Helper()
	return c.storeQuery(t, `SELECT repo, endpoint, cursor FROM exchange_bindings ORDER BY repo`)
}

// installationID returns the installation UUID the client registered via
// POST /origins (exchange_associations.installation — the value the
// server keys repo_origins rows by). Falls back to the legacy
// exchange_installation singleton for pre-association stores.
func (c *Client) installationID(t testingT) string {
	t.Helper()
	rows := c.storeQuery(t, `SELECT installation FROM exchange_associations LIMIT 1`)
	if len(rows) == 1 {
		return str(rows[0]["installation"])
	}
	rows = c.storeQuery(t, `SELECT id FROM exchange_installation LIMIT 1`)
	if len(rows) == 1 {
		return str(rows[0]["id"])
	}
	return ""
}

// exportGroups returns the client's exchange_exports rows: the portable
// change envelopes it has captured for upload, keyed by group id.
func (c *Client) exportGroups(t testingT) map[string]string {
	t.Helper()
	rows := c.storeQuery(t, `SELECT group_id, envelope FROM exchange_exports ORDER BY group_id`)
	out := map[string]string{}
	for _, r := range rows {
		out[str(r["group_id"])] = str(r["envelope"])
	}
	return out
}

// uploadAcks returns the group ids the server has acknowledged for this
// client's uploads (exchange_upload_ack).
func (c *Client) uploadAcks(t testingT) []string {
	t.Helper()
	rows := c.storeQuery(t, `SELECT group_id FROM exchange_upload_ack ORDER BY group_id`)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, str(r["group_id"]))
	}
	return out
}

// blobDir returns the client's spilled-content sidecar directory
// (<wip.db dir>/blobs) — where verified remote bytes land.
func (c *Client) blobDir(t testingT) string {
	t.Helper()
	db := c.StoreDB(t)
	if db == "" {
		t.Fatalf("clientjourneys: client %s has no store (wip.db) yet", c.name)
	}
	return filepath.Join(filepath.Dir(db), "blobs")
}

// nodeLocators returns every live node's (id, kind, locator) — used to
// prove a remote birth materialized as the SAME identity on both clients.
func (c *Client) nodeLocators(t testingT) []map[string]any {
	t.Helper()
	return c.storeQuery(t, `SELECT id, kind, locator FROM nodes ORDER BY id`)
}

// str/num decode sqlite3 -json cell values (TEXT → string, INTEGER →
// float64 via encoding/json).
func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}
