package main

import (
	"fmt"
	"os"

	"github.com/epnmanikandan/agentguard/internal/cli"
)

var (
	version = "0.2.0-phase1"
	commit  = "dev"
)

func main() {
	root := cli.NewRootCmd(version, commit)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
