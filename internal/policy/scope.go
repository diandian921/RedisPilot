package policy

import (
	"github.com/google/uuid"
	"strings"
)

// nil is the explicitly supported legacy local profile. A non-nil scope
// authorizes stable registry IDs, never aliases or user descriptions.
type Scope map[string]string

func Parse(raw string) (Scope, bool) {
	if raw == "" {
		return nil, true
	}
	out := Scope{}
	for _, rule := range strings.Split(raw, ",") {
		id, mode, _ := strings.Cut(rule, ":")
		u, err := uuid.Parse(id)
		if err != nil || id != u.String() || out[id] != "" || mode != "inspect" && mode != "read" && mode != "scan" {
			return Scope{}, false
		}
		out[id] = mode
	}
	return out, true
}
func (s Scope) Allows(id, op string) bool {
	mode := s[id]
	switch op {
	case "inspect":
		return s == nil || mode != ""
	case "read":
		return s == nil || mode == "read" || mode == "scan"
	case "scan":
		return s == nil || mode == "scan"
	}
	return false
}
func (s Scope) Operations(id string) []string {
	var ops []string
	for _, op := range []string{"inspect", "read", "scan"} {
		if s.Allows(id, op) {
			ops = append(ops, op)
		}
	}
	return ops
}
