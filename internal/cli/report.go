package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/privacy"
	"github.com/mani90/agentguard/internal/validate"
)

func newReportCmd() *cobra.Command {
	var (
		file       string
		importPath string
		importLogs string
		agent      string
		since      string
		project    string
		until      string
		threshold  float64
		jsonOut    bool
		share      bool
	)
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Analyze captured or imported traces",
		RunE: func(cmd *cobra.Command, args []string) (runErr error) {
			// Share mode must not echo local paths or private identifiers from
			// any error path, including flag parsing and discovery failures.
			defer func() { runErr = reportError(runErr, share) }()
			importMode := importPath != "" || importLogs != "" || !cmd.Flags().Changed("file")
			if importMode {
				if agent != "" && agent != "claude" {
					return fmt.Errorf("agent %q is not supported yet; available now: claude", agent)
				}
				cutoff, err := parseSince(since, time.Now())
				if err != nil {
					return err
				}
				end, err := parseUntil(until, time.Now())
				if err != nil {
					return err
				}
				paths := []string{}
				searched := []string{}
				input := importPath
				if input == "" && importLogs != "" && importLogs != "__auto__" {
					input = importLogs
				}
				if input == "" {
					paths, searched, err = validate.DiscoverClaudeLogs()
					if err != nil {
						return err
					}
				} else {
					paths = []string{input}
					searched = append(searched, input)
				}
				if len(paths) == 0 {
					if jsonOut {
						card := validate.AnalyzeTurns(nil)
						card.ApplyThreshold(threshold)
						return printReportScorecard(cmd.OutOrStdout(), card, true, share)
					}
					if share {
						fmt.Fprintln(cmd.OutOrStdout(), "No Claude Code transcripts found. Pass --path <file|directory> to select transcripts.")
						return nil
					}
					fmt.Fprintf(cmd.OutOrStdout(), "No Claude Code transcripts found. Searched: %s\nInstall/use Claude Code or pass --path <file|directory>.\n", strings.Join(searched, ", "))
					return nil
				}
				card, err := validate.AnalyzeClaudeLogs(paths, cutoff, end, project, threshold)
				if err != nil {
					return reportError(err, share)
				}
				return printReportScorecard(cmd.OutOrStdout(), card, jsonOut, share)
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
				return reportError(fmt.Errorf("no trace file at %s (run `agentguard validate` or pass --file/-f): %w", path, err), share)
			}
			card, err := validate.AnalyzeFile(path)
			if err != nil {
				return reportError(err, share)
			}
			card.ApplyThreshold(threshold)
			return printReportScorecard(cmd.OutOrStdout(), card, jsonOut, share)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "path to validation.jsonl (use explicitly to analyze proxy captures)")
	cmd.Flags().StringVar(&importPath, "path", "", "Claude JSONL transcript file or directory")
	cmd.Flags().StringVar(&importLogs, "import-claude-logs", "", "import Claude Code transcripts (optional value accepts a file/directory)")
	cmd.Flags().Lookup("import-claude-logs").NoOptDefVal = "__auto__"
	cmd.Flags().StringVar(&agent, "agent", "", "agent to import: claude (only supported agent currently)")
	cmd.Flags().StringVar(&since, "since", "", "include turns since a date (YYYY-MM-DD), 7d, or 30d")
	cmd.Flags().StringVar(&until, "until", "", "include turns through this date (YYYY-MM-DD)")
	cmd.Flags().StringVar(&project, "project", "", "only import paths containing this project substring")
	cmd.Flags().Float64Var(&threshold, "threshold", 20, "preventable-spend percentage that triggers GO")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "emit the scorecard as JSON")
	cmd.Flags().BoolVar(&share, "share", false, "emit a sanitized aggregate scorecard safe to share")
	return cmd
}

func reportError(err error, share bool) error {
	if err == nil || !share {
		return err
	}
	return fmt.Errorf("%s", privacy.ScrubShareText(err.Error()))
}

func parseSince(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	if strings.HasSuffix(value, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if err != nil || days <= 0 {
			return time.Time{}, fmt.Errorf("invalid date range %q; use YYYY-MM-DD or a positive duration such as 7d", value)
		}
		return now.Add(-time.Duration(days) * 24 * time.Hour), nil
	}
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q; use YYYY-MM-DD", value)
	}
	return parsed.UTC(), nil
}

func parseUntil(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q; use YYYY-MM-DD", value)
	}
	return parsed.UTC().Add(24*time.Hour - time.Nanosecond), nil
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

func printReportScorecard(w io.Writer, card *validate.Scorecard, jsonOut, share bool) error {
	if !share {
		return printScorecard(w, card, jsonOut)
	}
	return printSharedScorecard(w, card, jsonOut)
}

func printSharedScorecard(w io.Writer, card *validate.Scorecard, jsonOut bool) error {
	safe := validate.SanitizeForShare(card)
	var buf bytes.Buffer
	if jsonOut {
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(safe); err != nil {
			return err
		}
		_, err := io.WriteString(w, privacy.ScrubShareText(buf.String()))
		return err
	}
	// Render into a buffer so terminal color codes are never included in a
	// pasted share output.
	validate.PrintScorecard(&buf, safe)
	out := privacy.ScrubShareText(buf.String())
	out += "\nSHARE-SAFE · aggregate scorecard only; paths, session IDs, project names, prompts, and secret values are excluded.\n"
	_, err := io.WriteString(w, out)
	return err
}
