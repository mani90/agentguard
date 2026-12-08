package tree

import (
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/telemetry"
)

func TestBuildGroupsSessionsIntoAgents(t *testing.T) {
	now := time.Now()
	anchors := map[string]telemetry.Anchor{
		"dir:/work/repo":   {Key: "dir:/work/repo", Name: "repo"},
		"dir:/work/repo/a": {Key: "dir:/work/repo/a", Name: "a", Parent: "dir:/work/repo"},
	}
	sessions := []monitor.Session{
		{ID: "s1", AgentKey: "dir:/work/repo", Turns: 2, CostUSD: 0.5, LastSeen: now},
		{ID: "s2", AgentKey: "dir:/work/repo/a", Turns: 1, CostUSD: 0.25, LastSeen: now},
	}
	built := Build(sessions, anchors)
	if len(built.Roots) != 1 {
		t.Fatalf("roots = %d, want 1", len(built.Roots))
	}
	root := built.Roots[0]
	if root.Turns != 2 || root.SpendUSD != 0.5 {
		t.Fatalf("root totals = %d/$%.2f", root.Turns, root.SpendUSD)
	}
	if len(root.Children) != 1 {
		t.Fatalf("children = %d, want 1", len(root.Children))
	}
	child := root.Children[0]
	if child.Name != "a" || child.Depth != 1 {
		t.Fatalf("child = %q depth %d", child.Name, child.Depth)
	}
	if len(child.Sessions) != 1 || child.Sessions[0] != "s2" {
		t.Fatalf("child sessions = %v", child.Sessions)
	}
	if !built.Buildup {
		t.Fatal("expected a fully attributed tree")
	}
}

func TestBuildFallsBackToSessionMatching(t *testing.T) {
	anchors := map[string]telemetry.Anchor{
		"dir:/work/repo": {Key: "dir:/work/repo", Name: "repo", Sessions: []string{"s1"}},
	}
	built := Build([]monitor.Session{{ID: "s1", Turns: 1}}, anchors)
	if !built.Buildup {
		t.Fatal("expected the session to be attributed through its anchor")
	}
	if built.Roots[0].Turns != 1 {
		t.Fatalf("root turns = %d, want 1", built.Roots[0].Turns)
	}

	stray := Build([]monitor.Session{{ID: "s1"}, {ID: "stray"}}, anchors)
	if stray.Buildup {
		t.Fatal("a session with no agent evidence must stay unanchored")
	}
	if len(stray.Roots) != 2 {
		t.Fatalf("roots = %d, want the anchored root plus the unanchored bucket", len(stray.Roots))
	}
	if stray.Roots[len(stray.Roots)-1].Name != Label {
		t.Fatalf("last root = %q, want %q", stray.Roots[len(stray.Roots)-1].Name, Label)
	}
}

func TestBuildKeepsDepthForNestedAgents(t *testing.T) {
	anchors := map[string]telemetry.Anchor{
		"dir:/w":   {Key: "dir:/w", Name: "w"},
		"dir:/w/a": {Key: "dir:/w/a", Name: "a", Parent: "dir:/w"},
		"dir:/w/b": {Key: "dir:/w/b", Name: "b", Parent: "dir:/w/a"},
	}
	sessions := []monitor.Session{
		{ID: "s1", AgentKey: "dir:/w"},
		{ID: "s2", AgentKey: "dir:/w/a"},
		{ID: "s3", AgentKey: "dir:/w/b"},
	}
	built := Build(sessions, anchors)
	if got := built.Nodes["dir:/w/b"].Depth; got != 2 {
		t.Fatalf("depth = %d, want 2", got)
	}
}
