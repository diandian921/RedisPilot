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
	"6615327c372fbf5bb1be87626eeda3a130bf435eda506dc13971d521eefc8561": "1.2.7",
	"5429e8ce794500fcb931b61e598a12b1e4cb0c007f34c83945637f679bc7ec14": "1.2.5..1.2.6",
	"6a32fa517e95ef8290048475b80a7e5b47963f6d1641c6b0dcc2deaa69d53681": "1.2.4",
	"dce11020cd6bb2e0821369ff6c4cde753375a2544f36f56ad508e3674e20c0cf": "1.2.2..1.2.3",
	"7a867beb2cb94220f30d73ebd9d25a6daa3c5a5bef25feaeefebd77e73b80c72": "1.2.1",
	"73197f3deb2eb8c889484f8468401d3ab810bfb150985cc65f58f9f97d0441b4": "1.1.0..1.2.0",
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
