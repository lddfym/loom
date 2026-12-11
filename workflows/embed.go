// Package workflows embeds Loom's built-in workflow documents.
//
// The Markdown files in this directory are both the shipped defaults and the
// human-readable documentation. Adding a workflow must not require a code
// change: drop a .md file here (or in .loom/workflows) and it is discovered.
package workflows

import "embed"

// FS holds the built-in workflow Markdown.
//
//go:embed *.md
var FS embed.FS
