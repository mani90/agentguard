package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/control"
	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/tui"
)

func newTopCmd() *cobra.Command {
	var file string
	var interval time.Duration
	var once bool
	var interactive bool
	var controlAddr string
	cmd := &cobra.Command{
		Use:   "top",
		Short: "Monitor captured turns live",
		Long:  "Tail the sanitized validation trace and display session spend, burn rate, context pressure, estimated routing savings, last tool, and repeated-signal loop risk.",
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
				in := cmd.InOrStdin()
				out := cmd.OutOrStdout()
				if monitor.IsTerminal(in) && monitor.IsTerminal(out) {
					tailer, err := monitor.OpenTailer(path)
					if err != nil {
						return err
					}
					cfg, _ := config.Load()
					controller := streamController(cfg, controlAddr)
					runErr := tui.RunWithTree(tailer, controller, interval, in, out, func() monitor.TreeOptions {
						return agentTreeOptions(tailer.Snapshot(time.Now()))
					})
					closeErr := tailer.Close()
					if runErr != nil {
						return runErr
					}
					return closeErr
				}
				return monitor.RunInteractiveWithTree(path, interval, in, out, agentTreeOptionsForFile(path))
			}
			return monitor.RunWithTree(path, interval, once, cmd.OutOrStdout(), agentTreeOptionsForFile(path))
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "validation JSONL path (default from config)")
	cmd.Flags().DurationVar(&interval, "interval", time.Second, "refresh interval (for example 250ms or 1s)")
	cmd.Flags().BoolVar(&once, "once", false, "render a single snapshot and exit")
	cmd.Flags().BoolVar(&interactive, "interactive", false, "open the full-screen session inspector on a terminal (line commands when piped)")
	cmd.Flags().StringVar(&controlAddr, "control", "", "proxy control endpoint for stream cancellation (default from config)")
	return cmd
}

type controlAdapter struct {
	client *control.Client
}

func (a *controlAdapter) Active(ctx context.Context) ([]tui.ActiveStream, error) {
	requests, err := a.client.Active(ctx)
	if err != nil {
		return nil, err
	}
	streams := make([]tui.ActiveStream, 0, len(requests))
	for _, req := range requests {
		streams = append(streams, tui.ActiveStream{
			SessionID: req.SessionID,
			Model:     req.Model,
			StartedAt: req.StartedAt,
		})
	}
	return streams, nil
}

func (a *controlAdapter) Cancel(ctx context.Context, sessionID string) (int, error) {
	return a.client.Cancel(ctx, sessionID)
}

func streamController(cfg *config.Config, endpoint string) tui.Controller {
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	if endpoint == "" {
		endpoint = cfg.ListenAddr
	}
	token, err := control.LoadToken(cfg.DataDir)
	if err != nil {
		return nil
	}
	client, err := control.NewClient(endpoint, token)
	if err != nil {
		return nil
	}
	return &controlAdapter{client: client}
}
