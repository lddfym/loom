// Command loom is a local-first terminal workspace for coding-agent CLIs.
package main

import (
	"os"

	"loom/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args[1:])) }
