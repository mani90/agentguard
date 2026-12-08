package telemetry

import (
	"testing"
)

func TestParseSessionMetaReadsSerializedMetadata(t *testing.T) {
	meta := ParseSessionMeta(`{"session_id":"sess-1","repo":"agentguard","pwd":"/work/repo/a-ui","parent":"sess-0"}`)
	if meta.ID != "sess-1" {
		t.Fatalf("id = %q, want sess-1", meta.ID)
	}
	if meta.Workspace != "/work/repo/a-ui" {
		t.Fatalf("workspace = %q", meta.Workspace)
	}
	if meta.Parent != "sess-0" {
		t.Fatalf("parent = %q", meta.Parent)
	}
}

func TestParseSessionMetaAcceptsPlainIdentifiers(t *testing.T) {
	if got := ParseSessionMeta("user_123_account_456_session_abc").ID; got != "session_abc" {
		t.Fatalf("id = %q, want session_abc", got)
	}
	if got := ParseSessionMeta("f4d269db-f7f4").ID; got != "f4d269db-f7f4" {
		t.Fatalf("id = %q", got)
	}
	if got := ParseSessionMeta("  "); got.ID != "" {
		t.Fatalf("blank metadata produced id %q", got.ID)
	}
}

func TestResolveAnchorsGroupsSessionsByWorkspace(t *testing.T) {
	sessions := []SessionMeta{
		{ID: "sess-a", Workspace: "/work/repo/a"},
		{ID: "sess-a-ui", Workspace: "/work/repo/a-ui", Parent: "sess-a"},
		{ID: "sess-unknown"},
	}
	anchors := ResolveAnchors(sessions, "/work/repo", nil)

	a := anchors[dirKey("/work/repo/a")]
	if a.Name != "a" {
		t.Fatalf("workspace anchor name = %q", a.Name)
	}
	if a.Parent != dirKey("/work/repo") {
		t.Fatalf("workspace anchor parent = %q", a.Parent)
	}
	ui := anchors[dirKey("/work/repo/a-ui")]
	if ui.Parent != a.Key {
		t.Fatalf("explicit parent link = %q, want %q", ui.Parent, a.Key)
	}
	if got := MatchSession(anchors, "sess-unknown"); got != dirKey("/work/repo") {
		t.Fatalf("launch session anchored to %q", got)
	}
	if got := MatchSession(anchors, "sess-a-ui"); got != ui.Key {
		t.Fatalf("session a-ui anchored to %q, want %q", got, ui.Key)
	}
}

func TestResolveAnchorsLinksClaudeSubagentTranscripts(t *testing.T) {
	sessions := []SessionMeta{{ID: "f4d269db-f7f4", Workspace: "/work/repo"}}
	transcripts := []string{
		"/Users/me/.claude/projects/-work-repo/f4d269db-f7f4/subagents/agent-a6d7abc.jsonl",
		"/Users/me/.claude/projects/-work-repo/f4d269db-f7f4/subagents/agent-b7e8.jsonl",
	}
	anchors := ResolveAnchors(sessions, "/work/repo", transcripts)
	parent := anchors[dirKey("/work/repo")]
	for _, id := range []string{"a6d7abc", "b7e8"} {
		child, ok := anchors[agentKey(id)]
		if !ok {
			t.Fatalf("missing anchor for subagent %s", id)
		}
		if child.Parent != parent.Key {
			t.Fatalf("subagent %s parent = %q, want %q", id, child.Parent, parent.Key)
		}
		if child.Name != id {
			t.Fatalf("subagent name = %q, want %q", child.Name, id)
		}
	}
}

func TestResolveAnchorsWithoutMetadataKeepsSingleRoot(t *testing.T) {
	anchors := ResolveAnchors(nil, "/work/repo", nil)
	if len(anchors) != 1 {
		t.Fatalf("anchors = %v, want the launch directory only", anchors)
	}
	root := anchors[dirKey("/work/repo")]
	if root.Parent != "" {
		t.Fatalf("root parent = %q", root.Parent)
	}
}
