package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/epnmanikandan/agentguard/internal/config"
	"github.com/epnmanikandan/agentguard/internal/monitor"
)

func newTopCmd() *cobra.Command {
	var file string
	var interval time.Duration
	var once bool
	var interactive bool
	cmd := &cobra.Command{
		Use:   "top",
		Short: "Monitor captured turns live",
		Long:  "Tail the sanitized validation trace and display session spend, burn rate, last tool, and repeated-signal loop risk.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if interactive && once {
				return fmt.Errorf("--interactive cannot be combined with --once")
			}
			path := file
			if path == "" {
				cfg, err := config.Load()
				if err != nil {
					return err
				}
				path = cfg.JSONLPath
			}
			if _, err := os.Stat(path); err != nil {
				return fmt.Errorf("no trace file at %s (start `agentguard validate` first): %w", path, err)
			}
			if interactive {
				return monitor.RunInteractive(path, interval, cmd.InOrStdin(), cmd.OutOrStdout())
			}
			return monitor.Run(path, interval, once, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "validation JSONL path (default from config)")
	cmd.Flags().DurationVar(&interval, "interval", time.Second, "refresh interval (for example 250ms or 1s)")
	cmd.Flags().BoolVar(&once, "once", false, "render a single snapshot and exit")
	cmd.Flags().BoolVar(&interactive, "interactive", false, "inspect and navigate sessions with keyboard or line commands")
	return cmd
}
