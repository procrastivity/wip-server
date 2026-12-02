package cases

import (
	"regexp"
	"testing"
	"time"
)

var ulidRe = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

func TestNewULIDFormat(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := NewULID()
		if !ulidRe.MatchString(id) {
			t.Fatalf("ULID %q fails contract alphabet/length", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ULID %q", id)
		}
		seen[id] = true
	}
}

func TestNewULIDMonotonic(t *testing.T) {
	a := NewULID()
	time.Sleep(5 * time.Millisecond)
	b := NewULID()
	if a >= b {
		t.Fatalf("ULIDs not time-ordered: %s >= %s", a, b)
	}
}

func TestNewInstallationIDIsUUID(t *testing.T) {
	id := NewInstallationID()
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		t.Fatalf("installation id %q is not UUID-shaped", id)
	}
}
