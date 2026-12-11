package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/control"
	"github.com/mani90/agentguard/internal/proxy"
	"github.com/mani90/agentguard/internal/telemetry"
	"github.com/mani90/agentguard/internal/validate"
)

func newValidateCmd() *cobra.Command {
	var (
		addr              string
		out               string
		anthropicUpstream string
		openaiUpstream    string
		verbose           bool
	)
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Start the passive localhost proxy",
		Long: `Start the Phase 0 proxy between your coding agent and the upstream
API. Requests are forwarded unchanged; sanitized turn metadata is appended
to a JSONL file for later scoring. Fail-open is always enabled.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			if addr != "" {
				cfg.ListenAddr = addr
			}
			if out != "" {
				cfg.JSONLPath = out
			}
			if anthropicUpstream != "" {
				cfg.AnthropicUpstreamURL = anthropicUpstream
			}
			if openaiUpstream != "" {
				cfg.OpenAIUpstreamURL = openaiUpstream
			}
			if verbose {
				cfg.Verbose = true
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			if err := cfg.EnsureDataDir(); err != nil {
				return fmt.Errorf("create data dir: %w", err)
			}
			controlToken, err := control.LoadOrCreateToken(cfg.DataDir)
			if err != nil {
				return err
			}
			launchDir, _ := os.Getwd()
			launchMeta := telemetry.ParseSessionMeta(os.Getenv("CLAUDE_CODE_SESSION_ID"))
			launchMeta.Workspace = launchDir
			agentKey := telemetry.MatchSession(
				telemetry.ResolveAnchors([]telemetry.SessionMeta{launchMeta}, launchDir, recentTranscripts()), launchMeta.ID)

			rec, err := validate.NewRecorder(cfg.JSONLPath)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			printValidateStartup(out, cfg.ListenAddr, rec.Path(), cfg.AnthropicUpstreamURL, cfg.OpenAIUpstreamURL, cfg.FailOpen)
			if cfg.AllowNonLoopback {
				fmt.Fprintln(out, "WARNING: non-loopback proxy exposure is enabled; every proxy request requires the control token.")
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			srv := proxy.NewServerWithOptions(cfg.ListenAddr, rec, cfg.Verbose, proxy.Options{
				AnthropicURL:     cfg.AnthropicUpstreamURL,
				OpenAIURL:        cfg.OpenAIUpstreamURL,
				MaxBodyBytes:     cfg.MaxBodyBytes,
				Control:          control.NewRegistry(),
				ControlToken:     controlToken,
				AllowNonLoopback: cfg.AllowNonLoopback,
				AgentKey:         agentKey,
			})
			runErr := srv.Run(ctx)
			closeErr := rec.Close()
			if runErr != nil {
				return runErr
			}
			if closeErr != nil {
				return closeErr
			}
			printValidateStopped(out, rec.Path())
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "listen address (overrides config)")
	cmd.Flags().StringVar(&out, "out", "", "JSONL output path (overrides config)")
	cmd.Flags().StringVar(&anthropicUpstream, "anthropic-upstream", "", "Anthropic-compatible upstream base URL (overrides config)")
	cmd.Flags().StringVar(&openaiUpstream, "openai-upstream", "", "OpenAI-compatible upstream base URL (overrides config)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "log each proxied turn")
	return cmd
}

func printValidateStartup(w io.Writer, listenAddr, recordingPath, anthropicURL, openaiURL string, failOpen bool) {
	color := cliColorEnabled(w)
	cliHeader(w, "validate", "PASSIVE PROXY", "PHASE 0  ·  LOCAL CAPTURE", 88, color)
	cliField(w, "LISTENING", "http://"+listenAddr, "36;1", 10, color)
	cliField(w, "RECORDING", recordingPath, "37", 10, color)
	cliField(w, "ANTHROPIC", anthropicURL, "37", 10, color)
	cliField(w, "OPENAI", openaiURL, "37", 10, color)
	cliField(w, "CONTROL", "http://"+listenAddr+control.Prefix, "37", 10, color)
	failState, failCode := "enabled", "32"
	if !failOpen {
		failState, failCode = "disabled", "31;1"
	}
	cliField(w, "FAIL-OPEN", failState, failCode, 10, color)
	cliRule(w, 88, color)
	fmt.Fprintf(w, "%s  %s\n\n", cliPaint("● Ready.", "32;1", color), cliPaint("Press Ctrl-C to stop.", "2", color))
}

func printValidateStopped(w io.Writer, recordingPath string) {
	color := cliColorEnabled(w)
	fmt.Fprintf(w, "%s  %s\n", cliPaint("● Capture stopped.", "32;1", color), cliPaint("Trace saved to "+recordingPath, "2", color))
}
