// Package compat holds the finite identities accepted only for offline migration.
package compat

import (
	_ "embed"
	"slices"
	"strings"
)

//go:embed stale-endpoints.txt
var endpoints string

func Retirable(version string) bool {
	return slices.Contains(strings.Fields(endpoints), version)
}

// The same six files shipped in several versions. Do not infer which
// executable installed them from a digest shared by all those releases.
var trees = map[string]string{
	"ce502b4592d7db4b8474743df64dcc72c0cdbedb79566c33351496e8891a08d3": "1.0.0-rc.5",
	"7e9a98698659cd74b2327b1087d0c4e3f4ba1a71932cbd6efc1bfcdbb2189593": "1.0.0-rc.6..1.0.2",
}

func PreviousSkill(digest string) string { return trees[digest] }
func IsPrevious(version string) bool {
	for _, known := range trees {
		if version == known {
			return true
		}
	}
	return false
}
