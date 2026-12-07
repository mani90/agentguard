package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/epnmanikandan/agentguard/internal/config"
	"github.com/epnmanikandan/agentguard/internal/validate"
)

func newReportCmd() *cobra.Command {
	var (
		file       string
		importPath string
		threshold  float64
		jsonOut    bool
	)
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Analyze captured or imported traces",
		RunE: func(cmd *cobra.Command, args []string) error {
			if importPath != "" {
				turns, err := validate.ImportClaudeLogs(importPath)
				if err != nil {
					return err
				}
				card := validate.AnalyzeTurns(turns)
				card.ApplyThreshold(threshold)
				return printScorecard(cmd.OutOrStdout(), card, jsonOut)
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
				return fmt.Errorf("no trace file at %s (run `agentguard validate` or pass --file/-f): %w", path, err)
			}
			card, err := validate.AnalyzeFile(path)
			if err != nil {
				return err
			}
			card.ApplyThreshold(threshold)
			return printScorecard(cmd.OutOrStdout(), card, jsonOut)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "path to validation.jsonl")
	cmd.Flags().StringVar(&importPath, "import-claude-logs", "", "import a Claude Code JSONL transcript")
	cmd.Flags().Float64Var(&threshold, "threshold", 20, "preventable-spend percentage that triggers GO")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "emit the scorecard as JSON")
	return cmd
}

func printScorecard(w io.Writer, card *validate.Scorecard, jsonOut bool) error {
	if jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(card)
	}
	validate.PrintScorecard(w, card)
	return nil
}
