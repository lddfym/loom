// Command loom-server serves the Web workspace and registered Runtimes.
package main

import (
	"os"

	"loom/internal/server"
)

func main() { os.Exit(server.Run(os.Args[1:])) }
