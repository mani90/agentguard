package cli

import (
	"io"

	"github.com/spf13/cobra"
)

func NewRootCmd(version, commit string) *cobra.Command {
	root := &cobra.Command{
		Use:   "agentguard",
		Short: "Local proxy, live monitor, and validator for AI coding agents",
		Long: `agentguard — local proxy, live monitor, and validation profiler

A pure-Go (CGO_ENABLED=0) localhost proxy that sits between coding agents
(Claude Code, Codex, Cursor, …) and upstream LLM APIs.

It records sanitized turn metadata and produces a Validation Scorecard
so you can quantify loop waste, over-provisioned frontier calls, and
secret-exposure events before building later phases.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.AddCommand(newValidateCmd())
	root.AddCommand(newTopCmd())
	root.AddCommand(newTreeCmd())
	root.AddCommand(newReportCmd())
	root.AddCommand(newVersionCmd(version, commit))

	return root
}

func newVersionCmd(version, commit string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(cmd *cobra.Command, args []string) {
			printVersion(cmd.OutOrStdout(), version, commit)
		},
	}
}

func printVersion(w io.Writer, version, commit string) {
	color := cliColorEnabled(w)
	cliHeader(w, "version", "BUILD INFO", "PHASE 1  ·  LIVE MONITOR", 56, color)
	cliField(w, "VERSION", version, "32;1", 8, color)
	cliField(w, "COMMIT", commit, "37", 8, color)
	cliField(w, "BUILD", "CGO_ENABLED=0 (pure Go)", "37", 8, color)
	cliRule(w, 56, color)
}
