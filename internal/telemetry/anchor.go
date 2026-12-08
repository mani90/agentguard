package telemetry

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

const (
	agentRoot      = "agentguard"
	unknownSession = "unidentified"
)

var serializedTaskID = regexp.MustCompile(`(?i)(?:^|[,{[[:space:]])["']?session_id["']?\s*:\s*["']([^"'\s,}]+)`)

// SessionMeta is the identifying part of a capture session. Harnesses that
// serialize their metadata as JSON also report the working directory and the
// parent agent, which is what makes the agent tree possible.
type SessionMeta struct {
	// ID is the normalized session key.
	ID string
	// Workspace is the working directory reported by the harness, if any.
	Workspace string
	// Parent is the parent agent or session reported by the harness, if any.
	Parent string
}

// ParseSessionMeta pulls the session identity out of a raw provider metadata
// value. Claude Code sends either a plain session string or a serialized JSON
// object; both forms are accepted.
func ParseSessionMeta(raw string) SessionMeta {
	raw = strings.TrimSpace(raw)
	meta := SessionMeta{}
	if strings.HasPrefix(raw, "{") {
		var payload struct {
			SessionID string `json:"session_id"`
			Pwd       string `json:"pwd"`
			Cwd       string `json:"cwd"`
			Workspace string `json:"workspace"`
			Parent    string `json:"parent"`
		}
		if json.Unmarshal([]byte(raw), &payload) == nil {
			meta.ID = strings.TrimSpace(payload.SessionID)
			meta.Workspace = firstSet(payload.Pwd, payload.Cwd, payload.Workspace)
			meta.Parent = strings.TrimSpace(payload.Parent)
		}
	}
	if meta.ID == "" {
		meta.ID = NormalizeSessionID(raw)
	}
	if meta.ID != unknownSession && !strings.Contains(strings.ToLower(raw), "session_id") {
		if i := strings.Index(raw, "session_"); i >= 0 {
			meta.ID = strings.TrimSpace(raw[i:])
		}
	}
	if meta.ID == unknownSession {
		meta.ID = ""
	}
	meta.Workspace = cleanDir(meta.Workspace)
	return meta
}

// owns reports whether the anchor owns a session key directly.
func (a Anchor) owns(sessionID string) bool {
	for _, session := range a.Sessions {
		if session == sessionID {
			return true
		}
	}
	return false
}

func firstSet(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// Anchor is one agent instance in the captured tree.
type Anchor struct {
	// Sessions lists the capture sessions attributed to the instance.
	Sessions []string
	// Key identifies the instance inside a trace.
	Key string
	// Name is the display name, usually the workspace directory.
	Name string
	// Parent is the Key of the agent that fanned this one out, empty at the root.
	Parent string
	// Match is a session prefix owned by the instance. Sessions that extend it
	// with a path separator inherit the agent.
	Match string
	// LastSeen is the most recent capture attributed to the instance.
	LastSeen time.Time
}

// ResolveAnchors builds the agent tree from the sessions seen in a trace, the
// directory the proxy was launched in, and any Claude Code transcripts on disk.
//
// Sessions that report their working directory become their own agent; the
// rest attach to the launch directory, because a single proxy serves exactly
// one workspace. Explicit parent metadata wins over transcript inference.
func ResolveAnchors(sessions []SessionMeta, launchDir string, transcripts []string) map[string]Anchor {
	nodes := map[string]*anchorNode{}
	root := ensureDirNode(nodes, cleanDir(launchDir))

	for _, meta := range sessions {
		dir := cleanDir(meta.Workspace)
		if dir == "" {
			if meta.ID != "" {
				root.sessions = append(root.sessions, meta.ID)
			}
			continue
		}
		node := ensureDirNode(nodes, dir)
		if meta.Parent != "" {
			node.explicitParent = meta.Parent
		}
		node.sessions = append(node.sessions, meta.ID)
	}
	for _, file := range transcripts {
		attachTranscript(nodes, file)
	}
	linkExplicitParents(nodes)
	attachOrphans(nodes, root)

	out := make(map[string]Anchor, len(nodes))
	for key, node := range nodes {
		anchor := Anchor{Key: key, Name: node.name, Match: node.match, LastSeen: node.lastSeen, Sessions: append([]string(nil), node.sessions...)}
		if node.parent != nil && node.parent != node {
			anchor.Parent = node.parent.key
		}
		out[key] = anchor
	}
	return out
}

type anchorNode struct {
	key            string
	name           string
	match          string
	parent         *anchorNode
	explicitParent string
	sessions       []string
	lastSeen       time.Time
}

func dirKey(dir string) string {
	if dir == "" {
		return agentRoot
	}
	return "dir:" + dir
}

func ensureDirNode(nodes map[string]*anchorNode, dir string) *anchorNode {
	key := dirKey(dir)
	if node, ok := nodes[key]; ok {
		return node
	}
	name := baseName(dir)
	if name == "" {
		name = agentRoot
	}
	node := &anchorNode{key: key, name: name, match: dir}
	nodes[key] = node
	return node
}

func agentKey(id string) string {
	return "agent:" + id
}

// attachTranscript records a Claude Code sub-agent transcript as a child of
// the session whose directory contains it.
func attachTranscript(nodes map[string]*anchorNode, file string) {
	parentSession, agentID, ok := splitTranscript(file)
	if !ok {
		return
	}
	key := agentKey(agentID)
	node, exists := nodes[key]
	if !exists {
		node = &anchorNode{key: key, name: agentID}
		nodes[key] = node
	}
	for _, candidate := range nodes {
		if candidate == node {
			continue
		}
		for _, session := range candidate.sessions {
			if session == parentSession {
				node.parent = candidate
				return
			}
		}
	}
	// A transcript from an unrelated project must not join this tree.
	delete(nodes, key)
}

// splitTranscript recovers the parent session ID and agent ID from a Claude
// Code sub-agent transcript such as <project>/<session>/subagents/agent-<id>.jsonl.
func splitTranscript(file string) (string, string, bool) {
	path := strings.TrimSuffix(strings.TrimSpace(file), ".jsonl")
	slash := strings.LastIndex(path, "/")
	if slash < 0 {
		return "", "", false
	}
	name := path[slash+1:]
	if !strings.HasPrefix(name, "agent-") {
		return "", "", false
	}
	agentID := strings.TrimSpace(strings.TrimPrefix(name, "agent-"))
	if agentID == "" {
		return "", "", false
	}
	dir := path[:slash]
	if base := baseName(dir); base == "subagents" {
		dir = dir[:strings.LastIndex(dir, "/")]
	}
	parent := baseName(dir)
	if parent == "" {
		return "", "", false
	}
	return parent, agentID, true
}

// linkExplicitParents resolves parent references given by harness metadata.
func linkExplicitParents(nodes map[string]*anchorNode) {
	for _, node := range nodes {
		if node.explicitParent == "" {
			continue
		}
		id := node.explicitParent
		for _, candidate := range nodes {
			if candidate == node {
				continue
			}
			if candidate.key == id || candidate.key == agentKey(id) || candidate.key == dirKey(cleanDir(id)) {
				node.parent = candidate
				break
			}
			match := false
			for _, session := range candidate.sessions {
				if session == id || session == strings.TrimPrefix(id, "session:") {
					match = true
					break
				}
			}
			if match {
				node.parent = candidate
				break
			}
		}
	}
}

// attachOrphans makes every remaining agent a child of the launch directory so
// the tree always has a single visible root.
func attachOrphans(nodes map[string]*anchorNode, root *anchorNode) {
	if root == nil {
		return
	}
	for _, node := range nodes {
		if node == root || node.parent != nil {
			continue
		}
		node.parent = root
	}
}

// cleanDir normalizes a workspace path that agents embed in metadata.
func cleanDir(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	absolute := strings.HasPrefix(raw, "/")
	pieces := make([]string, 0, 8)
	for _, piece := range strings.Split(raw, "/") {
		if piece == "" || piece == "." {
			continue
		}
		pieces = append(pieces, piece)
	}
	dir := strings.Join(pieces, "/")
	if absolute && dir != "" {
		return "/" + dir
	}
	return dir
}

func baseName(dir string) string {
	if i := strings.LastIndex(dir, "/"); i >= 0 {
		return dir[i+1:]
	}
	return dir
}

// StartsCorrelation reports whether a session key belongs to an anchor whose
// match prefix covers it.
func StartsCorrelation(match, sessionID string) bool {
	if match == "" || sessionID == "" {
		return false
	}
	return sessionID == match || strings.HasPrefix(sessionID, match+"/")
}

// MatchSession returns the anchor key that owns a session: the most specific
// workspace, breaking ties by the most recently active instance.
func MatchSession(agents map[string]Anchor, sessionID string) string {
	id := NormalizeSessionID(sessionID)
	if id == unknownSession {
		return ""
	}
	best := ""
	bestLen := -1
	var bestSeen time.Time
	for key, anchor := range agents {
		if anchor.owns(id) {
			return key
		}
	}
	for key, anchor := range agents {
		if !StartsWithDir(anchor) || !StartsCorrelation(anchor.Match, id) {
			continue
		}
		if len(anchor.Match) > bestLen || (len(anchor.Match) == bestLen && anchor.LastSeen.After(bestSeen)) {
			best, bestLen, bestSeen = key, len(anchor.Match), anchor.LastSeen
		}
	}
	return best
}

// StartsWithDir reports whether the anchor is a workspace anchor.
func StartsWithDir(a Anchor) bool {
	return strings.HasPrefix(a.Key, "dir:")
}
