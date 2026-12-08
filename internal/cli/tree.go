package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/tree"
)

func newTreeCmd() *cobra.Command {
	var (
		file    string
		jsonOut bool
	)
	cmd := &cobra.Command{
		Use:   "tree",
		Short: "Show the parent/child agent tree behind a trace",
		Long: "Reconstruct which agent fanned out which sub-agent. Sessions are correlated by the" +
			" workspace and parent metadata captured at request time and by Claude Code sub-agent" +
			" transcripts on disk.",
		RunE: func(cmd *cobra.Command, args []string) error {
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
			records, err := monitor.ReadRecords(path)
			if err != nil {
				return err
			}
			state := &monitor.State{}
			for _, record := range records {
				state.Add(record)
			}
			snapshot := state.Snapshot(time.Now())
			built := tree.Build(snapshot.Sessions, agentAnchors(snapshot.Sessions))
			return printAgentTree(cmd.OutOrStdout(), built, snapshot, jsonOut)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "validation JSONL path (default from config)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "emit the tree as JSON")
	return cmd
}

type agentTreeJSON struct {
	Name     string          `json:"name"`
	Key      string          `json:"key,omitempty"`
	Turns    int             `json:"turns"`
	SpendUSD float64         `json:"spend_usd"`
	Sessions []string        `json:"sessions,omitempty"`
	Children []agentTreeJSON `json:"children,omitempty"`
}

func printAgentTree(w io.Writer, built tree.Tree, snapshot monitor.Snapshot, jsonOut bool) error {
	if jsonOut {
		payload := make([]agentTreeJSON, 0, len(built.Roots))
		for _, root := range built.Roots {
			payload = append(payload, treeNodeJSON(root))
		}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(encoded))
		return err
	}
	color := cliColorEnabled(w)
	cliHeader(w, "tree", "AGENT TREE", "PARENT / CHILD CORRELATION", 64, color)
	cliField(w, "AGENTS", fmt.Sprint(len(built.Nodes)), "37", 9, color)
	cliField(w, "SESSIONS", fmt.Sprint(len(snapshot.Sessions)), "37", 9, color)
	cliField(w, "CORRELATED", map[bool]string{true: "yes", false: "partial"}[built.Buildup], "32;1", 9, color)
	cliRule(w, 64, color)
	if len(built.Roots) == 0 {
		fmt.Fprintf(w, "  %s\n", cliPaint("No agent captured yet. Start `agentguard validate` from your project directory.", "2", color))
		return nil
	}
	var walk func(node *tree.Node, last bool)
	walk = func(node *tree.Node, last bool) {
		indent := strings.Repeat("  ", node.Depth)
		connector := ""
		if node.Depth > 0 {
			connector = "├─ "
			if last {
				connector = "└─ "
			}
		}
		code := "1"
		if node.Key == "" {
			code = "33;1"
		}
		line := fmt.Sprintf("  %s%s%s  %s  %s", indent, connector,
			cliPaint(node.Name, code, color),
			cliPaint(fmt.Sprintf("%d turn(s)", node.Turns), "37", color),
			cliPaint(fmt.Sprintf("$%.4f", node.SpendUSD), "33;1", color))
		fmt.Fprintln(w, line)
		for i, child := range node.Children {
			walk(child, i == len(node.Children)-1)
		}
	}
	for _, root := range built.Roots {
		walk(root, true)
	}
	cliRule(w, 64, color)
	return nil
}

func treeNodeJSON(node *tree.Node) agentTreeJSON {
	out := agentTreeJSON{
		Name:     node.Name,
		Key:      node.Key,
		Turns:    node.Turns,
		SpendUSD: node.SpendUSD,
		Sessions: node.Sessions,
	}
	for _, child := range node.Children {
		out.Children = append(out.Children, treeNodeJSON(child))
	}
	return out
}
