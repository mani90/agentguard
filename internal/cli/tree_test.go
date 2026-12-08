package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/tree"
)

func sampleTree() tree.Tree {
	root := &tree.Node{Key: "dir:/work/repo", Name: "repo", Turns: 4, SpendUSD: 0.5}
	child := &tree.Node{Key: "agent:a1", Name: "a1", Parent: root, Depth: 1, Turns: 2, SpendUSD: 0.25}
	root.Children = []*tree.Node{child}
	return tree.Tree{Roots: []*tree.Node{root}, Nodes: map[string]*tree.Node{"dir:/work/repo": root, "agent:a1": child}, Buildup: true}
}

func TestPrintAgentTreeRendersHierarchy(t *testing.T) {
	var out bytes.Buffer
	snapshot := monitor.Snapshot{UpdatedAt: time.Now(), Sessions: []monitor.Session{{ID: "s1"}}}
	if err := printAgentTree(&out, sampleTree(), snapshot, false); err != nil {
		t.Fatal(err)
	}
	rendered := out.String()
	for _, want := range []string{"AGENT TREE", "repo", "a1", "4 turn(s)", "$0.5000", "└─ "} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("tree output missing %q:\n%s", want, rendered)
		}
	}
}

func TestPrintAgentTreeEmitsJSON(t *testing.T) {
	var out bytes.Buffer
	if err := printAgentTree(&out, sampleTree(), monitor.Snapshot{}, true); err != nil {
		t.Fatal(err)
	}
	var decoded []agentTreeJSON
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if len(decoded) != 1 || len(decoded[0].Children) != 1 {
		t.Fatalf("unexpected shape: %+v", decoded)
	}
	if decoded[0].Children[0].Name != "a1" {
		t.Fatalf("child = %q", decoded[0].Children[0].Name)
	}
}

func TestPrintAgentTreeExplainsEmptyCapture(t *testing.T) {
	var out bytes.Buffer
	if err := printAgentTree(&out, tree.Tree{}, monitor.Snapshot{}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No agent captured yet") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}

func TestTreeCommandNeedsATrace(t *testing.T) {
	cmd := newTreeCmd()
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"--file", t.TempDir() + "/missing.jsonl"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "no trace file") {
		t.Fatalf("expected a missing-trace error, got %v", err)
	}
}
