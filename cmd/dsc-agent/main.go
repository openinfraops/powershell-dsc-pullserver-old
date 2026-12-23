// Command dsc-agent is a Windows service that replaces the LCM's pull
// behaviour on a node while reusing the LCM's execution engine.
//
// This scaffold ships only the `version` subcommand. The full CLI (run, enroll,
// install, uninstall, status, diagnose, config, lcm) lands with WP1.
package main

import (
	"fmt"
	"os"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/agent/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version.Short())
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "Usage: dsc-agent <command> [args]\n")
	fmt.Fprintf(os.Stderr, "Commands:\n")
	fmt.Fprintf(os.Stderr, "  version    print the agent version and exit\n")
}
