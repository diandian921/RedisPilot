// gate:file scope
package policy

import (
	"strings"

	"github.com/google/uuid"
)

// nil is the explicitly supported legacy local profile. A non-nil scope
// authorizes stable registry IDs, never aliases or user descriptions.
type Scope map[string]Action

func Parse(raw string) (Scope, bool) {
	if raw == "" {
		return nil, true
	}
	out := Scope{}
	for _, rule := range strings.Split(raw, ",") {
		id, text, _ := strings.Cut(rule, ":")
		mode := Action(text)
		u, err := uuid.Parse(id)
		// Legacy SQLite migrations assigned lowercase 32-hex IDs. Keep the
		// exact spelling as the key: two distinct IDs never share a grant.
		if err != nil || (id != u.String() && id != strings.ReplaceAll(u.String(), "-", "")) || out[id] != "" || mode != Inspect && mode != Read && mode != Scan {
			return Scope{}, false
		}
		out[id] = mode
	}
	return out, true
}
func (s Scope) Allows(id string, op Action) bool {
	mode := s[id]
	switch op {
	case Inspect:
		return s == nil || mode == Inspect || mode == Read || mode == Scan
	case Read:
		return s == nil || mode == Read || mode == Scan
	case Scan:
		return s == nil || mode == Scan
	}
	return false
}
func (s Scope) Operations(id string) []string {
	var ops []string
	for _, op := range []Action{Inspect, Read, Scan} {
		if s.Allows(id, op) {
			ops = append(ops, string(op))
		}
	}
	return ops
}
