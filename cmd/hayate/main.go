// Command hayate drives the Hayate app from the command line, and serves
// it to AI agents (hayate mcp). The app's own binary is the same command
// (hayate install links it); this one is for go install.
package main

import (
	"os"
	"runtime/debug"

	"github.com/vaakian/hayate/internal/cli"
)

func main() {
	version := "dev"
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = bi.Main.Version
	}
	os.Exit(cli.Main(os.Args[1:], cli.DefaultEnv(version, false)))
}
