package runner

import (
	"bytes"
	"sort"
	"strings"
	"sync"
)

// Secrets is the run-scoped registry of secret byte values (§5.4). Every
// known secret — runner-generated passwords, issued bearer tokens, session
// and XSRF cookie values, denylist-discovered JSON values — is registered
// here so the recorder can substitute it out of captured bytes and the
// post-write scan can prove nothing leaked.
//
// Secrets are held in memory only; they are never serialized into evidence.
type Secrets struct {
	mu      sync.Mutex
	entries map[string]string // secret bytes → redaction marker
}

// NewSecrets returns an empty registry.
func NewSecrets() *Secrets {
	return &Secrets{entries: map[string]string{}}
}

// Add registers a secret value with the marker used when it is substituted
// out of captured bytes (e.g. "<redacted:password>"). Empty and very short
// values are ignored: substituting them would corrupt unrelated bytes and
// they cannot be credentials.
func (s *Secrets) Add(value, marker string) {
	s.add(value, marker, 8)
}

// AddCredential registers a value discovered under a JSON denylist key
// (§5.4). Denylist fields are credentials by schema, so even short values
// are substituted — under-redaction leaks secrets, over-redaction of a
// genuinely credential field is the safe direction.
func (s *Secrets) AddCredential(value, marker string) {
	s.add(value, marker, 1)
}

func (s *Secrets) add(value, marker string, minLen int) {
	if len(value) < minLen {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.entries[value]; !exists {
		s.entries[value] = marker
	}
}

// snapshot returns the substitution set sorted longest-first so overlapping
// secrets redact completely (§5.4: "longest-match-first").
func (s *Secrets) snapshot() []secretEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]secretEntry, 0, len(s.entries))
	for v, m := range s.entries {
		out = append(out, secretEntry{value: v, marker: m})
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].value) != len(out[j].value) {
			return len(out[i].value) > len(out[j].value)
		}
		return out[i].value < out[j].value
	})
	return out
}

type secretEntry struct {
	value  string
	marker string
}

// substitute replaces every known secret value in body with its marker,
// longest-match-first. Only the secret byte sequences change; every other
// byte remains wire-identical (§5.4).
func (s *Secrets) substitute(body []byte) []byte {
	for _, e := range s.snapshot() {
		if bytes.Contains(body, []byte(e.value)) {
			body = bytes.ReplaceAll(body, []byte(e.value), []byte(e.marker))
		}
	}
	return body
}

// values returns all registered secret values for the post-write scan
// (§5.4 self-check).
func (s *Secrets) values() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.entries))
	for v := range s.entries {
		out = append(out, v)
	}
	return out
}

// CookieValue extracts the value half of a "name=value" cookie pair.
func CookieValue(pair string) string {
	if i := strings.IndexByte(pair, '='); i >= 0 {
		return pair[i+1:]
	}
	return ""
}
