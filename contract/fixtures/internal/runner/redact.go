package runner

import (
	"bytes"
	"encoding/json"
	"strings"
)

// denylistKeys are the JSON object keys whose values are credentials or
// session material (§5.4, profile §4 J1–J3). Bodies are parsed ONLY to
// discover these — never to re-serialize for evidence.
var denylistKeys = map[string]bool{
	"password":              true,
	"password_confirmation": true,
	"current_password":      true,
	"token":                 true,
	"secret":                true,
	"remember_token":        true,
	"session":               true,
}

// secretDiscovery pairs a denylist-held value with the key that held it, so
// the substitution marker can name the credential kind.
type secretDiscovery struct {
	key   string
	value string
}

// redactBody applies §5.4 to one message body:
//
//  1. If the body is JSON (per Content-Type), parse it ONLY to discover
//     denylist secret values, which join the substitution set.
//  2. Substitute every known secret value in the raw bytes, longest-first.
//  3. If a denylisted value cannot be located verbatim in the raw bytes
//     (e.g. it appears JSON-escaped), fall back to a parsed-redacted JSON
//     projection and report projection=true — a recorded fidelity caveat,
//     never silent.
//
// It returns the bytes to store as evidence plus whether a projection was
// used. sha256/byte-count evidence always describes the wire bytes and is
// computed by the caller before this runs.
func (s *Secrets) redactBody(body []byte, contentType string) (redacted []byte, projection bool) {
	isJSON := strings.Contains(strings.ToLower(contentType), "json")
	var parsed any
	var discovered []secretDiscovery
	var unescapable bool
	if isJSON && len(body) > 0 {
		if err := json.Unmarshal(body, &parsed); err == nil {
			discovered = discoverSecrets(parsed)
			for _, d := range discovered {
				s.AddCredential(d.value, "<redacted:"+d.key+">")
				// A value that does not appear verbatim in the raw bytes
				// (JSON escaping differs) cannot be substituted; it forces
				// the parsed-redacted projection for this body.
				if !bytes.Contains(body, []byte(d.value)) {
					unescapable = true
				}
			}
		}
	}
	out := s.substitute(body)
	if unescapable {
		return projectJSON(parsed, s), true
	}
	return out, false
}

// discoverSecrets walks a decoded JSON document and returns every string
// value stored under a denylist key (§5.4).
func discoverSecrets(v any) []secretDiscovery {
	var out []secretDiscovery
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if denylistKeys[strings.ToLower(k)] {
					collectSecrets(k, val, &out)
				}
				walk(val)
			}
		case []any:
			for _, val := range t {
				walk(val)
			}
		}
	}
	walk(v)
	return out
}

// collectSecrets gathers string values (including inside arrays/objects
// under a denylist key).
func collectSecrets(key string, v any, out *[]secretDiscovery) {
	switch t := v.(type) {
	case string:
		*out = append(*out, secretDiscovery{key: strings.ToLower(key), value: t})
	case []any:
		for _, e := range t {
			collectSecrets(key, e, out)
		}
	case map[string]any:
		for _, e := range t {
			collectSecrets(key, e, out)
		}
	}
}

// projectJSON produces the parsed-redacted JSON projection used when a
// denylisted secret cannot be substituted verbatim (§5.4). Denylist-keyed
// values and any string containing a known secret are replaced by markers;
// the result is re-serialized — a recorded fidelity caveat.
func projectJSON(v any, s *Secrets) []byte {
	redacted := redactValue(v, s)
	out, err := json.Marshal(redacted)
	if err != nil {
		return []byte(`{"redaction_projection_error":true}`)
	}
	return out
}

func redactValue(v any, s *Secrets) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if denylistKeys[strings.ToLower(k)] {
				out[k] = "<redacted:secret>"
				continue
			}
			out[k] = redactValue(val, s)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = redactValue(val, s)
		}
		return out
	case string:
		// Substitute known secrets embedded in string values.
		b := []byte(t)
		for _, e := range s.snapshot() {
			b = bytes.ReplaceAll(b, []byte(e.value), []byte(e.marker))
		}
		return string(b)
	default:
		return v
	}
}
