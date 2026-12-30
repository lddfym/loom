// Command loom-runtime registers only the local Harnesses selected by the operator.
package main

import (
	"os"

	"loom/internal/runtime/worker"
)

func main() { os.Exit(worker.Main(os.Args[1:])) }
