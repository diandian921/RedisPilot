// Package skills contains the exact Markdown payload shipped with the CLI.
package skills

import "embed"

//go:embed redispilot/SKILL.md redispilot/references/*.md
var Files embed.FS
