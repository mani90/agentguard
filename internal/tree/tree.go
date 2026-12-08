// Package tree reconstructs the parent/child agent tree behind a capture.
package tree

import (
	"sort"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/telemetry"
)

// Label is the display name of a session with no known agent instance.
const Label = "unanchored"

// Node is one agent instance and the captures attributed to it.
type Node struct {
	// Key is the agent instance identity; empty identifies unanchored sessions.
	Key string
	// Name is the instance name, usually its workspace directory.
	Name string
	// Parent references the parent node, or is nil for a root.
	Parent *Node
	// Depth is the number of ancestors, 0 for a root.
	Depth int
	// Sessions lists the capture sessions of this instance.
	Sessions []string
	// Turns, SpendUSD, and LastSeen aggregate this instance's own captures.
	Turns    int
	SpendUSD float64
	LastSeen time.Time
	// Children are the fan-out agents, sorted by name.
	Children []*Node
}

// Tree is the reconstructed agent hierarchy.
type Tree struct {
	// Roots are the top-level nodes, sorted by name.
	Roots []*Node
	// Nodes indexes every node by key.
	Nodes map[string]*Node
	// Buildup reports whether every captured session was attributed.
	Buildup bool
}

// Build groups snapshot sessions into agent instances. The anchors come from
// telemetry.ResolveAnchors at capture time and are stamped on each turn, so
// the tree never depends on which sessions happen to be live.
func Build(sessions []monitor.Session, anchors map[string]telemetry.Anchor) Tree {
	t := Tree{Nodes: make(map[string]*Node, len(anchors)+1)}
	for key, anchor := range anchors {
		t.Nodes[key] = &Node{Key: key, Name: anchor.Name}
	}
	loose := &Node{Key: "", Name: Label}
	for _, session := range sessions {
		key := agentFor(session, anchors)
		node := t.Nodes[key]
		if key == "" || node == nil {
			node = loose
		}
		node.Sessions = append(node.Sessions, session.ID)
		node.Turns += session.Turns
		node.SpendUSD += session.CostUSD
		if session.LastSeen.After(node.LastSeen) {
			node.LastSeen = session.LastSeen
		}
	}
	for key, anchor := range anchors {
		node := t.Nodes[key]
		if node == nil || anchor.Parent == "" {
			continue
		}
		if parent := t.Nodes[anchor.Parent]; parent != nil && parent != node {
			node.Parent = parent
			parent.Children = append(parent.Children, node)
		}
	}
	if len(loose.Sessions) > 0 {
		t.Nodes[""] = loose
	}
	for _, node := range t.Nodes {
		if node.Parent != nil || node.Key == "" {
			continue
		}
		t.Roots = append(t.Roots, node)
	}
	if len(loose.Sessions) > 0 {
		t.Roots = append(t.Roots, loose)
	}
	t.assignDepth()
	t.sortNodes()
	t.Buildup = len(anchors) > 0 && len(loose.Sessions) == 0
	return t
}

func (t *Tree) assignDepth() {
	var walk func(node *Node, depth int)
	walk = func(node *Node, depth int) {
		node.Depth = depth
		for _, child := range node.Children {
			walk(child, depth+1)
		}
	}
	for _, root := range t.Roots {
		walk(root, 0)
	}
}

func (t *Tree) sortNodes() {
	for _, node := range t.Nodes {
		sort.Slice(node.Children, func(i, j int) bool {
			if node.Children[i].Name == node.Children[j].Name {
				return node.Children[i].Key < node.Children[j].Key
			}
			return node.Children[i].Name < node.Children[j].Name
		})
		sort.Strings(node.Sessions)
	}
	sort.Slice(t.Roots, func(i, j int) bool {
		li, lj := t.Roots[i].Key == "", t.Roots[j].Key == ""
		if li != lj {
			return lj
		}
		if t.Roots[i].Name == t.Roots[j].Name {
			return t.Roots[i].Key < t.Roots[j].Key
		}
		return t.Roots[i].Name < t.Roots[j].Name
	})
}

// agentFor resolves the instance for a session. A stamped key wins so the
// session keeps its place even after its workspace goes quiet; otherwise the
// session is matched against the anchors' workspace prefixes.
func agentFor(session monitor.Session, anchors map[string]telemetry.Anchor) string {
	if key := session.AgentKey; key != "" {
		if _, ok := anchors[key]; ok {
			return key
		}
	}
	return telemetry.MatchSession(anchors, session.ID)
}

// NameOf returns the display name recorded for an agent key.
func NameOf(anchors map[string]telemetry.Anchor, key string) string {
	if key == "" {
		return Label
	}
	if anchor, ok := anchors[key]; ok && anchor.Name != "" {
		return anchor.Name
	}
	if i := strings.LastIndex(key, ":"); i >= 0 && i+1 < len(key) {
		return key[i+1:]
	}
	return key
}
