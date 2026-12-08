package cli

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/telemetry"
)

// maxTranscripts bounds how many Claude Code transcripts are scanned per poll.
const maxTranscripts = 200

// agentTreeOptions derives the hierarchy for a snapshot. Anchors are
// recomputed for the sessions in view so a long-running display keeps up with
// newly forked agents.
func agentTreeOptions(s monitor.Snapshot) monitor.TreeOptions {
	return monitor.TreeOptions{Sessions: s.Sessions, Anchors: agentAnchors(s.Sessions)}
}

// agentTreeOptionsForFile derives the hierarchy directly from a trace file.
func agentTreeOptionsForFile(path string) monitor.TreeOptions {
	records, err := monitor.ReadRecords(path)
	if err != nil {
		return monitor.TreeOptions{}
	}
	state := &monitor.State{}
	for _, record := range records {
		state.Add(record)
	}
	return agentTreeOptions(state.Snapshot(time.Now()))
}

// agentAnchors resolves the tree from the working directory the proxy was
// launched in and from the Claude Code transcripts written so far.
func agentAnchors(sessions []monitor.Session) map[string]telemetry.Anchor {
	metas := make([]telemetry.SessionMeta, 0, len(sessions))
	for _, session := range sessions {
		metas = append(metas, telemetry.SessionMeta{
			ID:        session.ID,
			Workspace: session.AgentWorkspace,
			Parent:    session.AgentParent,
		})
	}
	launchDir, _ := os.Getwd()
	return telemetry.ResolveAnchors(metas, launchDir, recentTranscripts())
}

// recentTranscripts lists Claude Code transcripts, newest first. Sub-agent
// transcripts are named <session>/agent-<id>.jsonl.
func recentTranscripts() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	root := filepath.Join(home, ".claude", "projects")
	if _, err := os.Stat(root); err != nil {
		return nil
	}
	type entry struct {
		path string
		mod  time.Time
	}
	var files []entry
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files = append(files, entry{path: path, mod: info.ModTime()})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > maxTranscripts {
		files = files[:maxTranscripts]
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.path)
	}
	return out
}
