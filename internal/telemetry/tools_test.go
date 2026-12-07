package telemetry

import "testing"

func TestIsReadOnlyTools(t *testing.T) {
	if IsReadOnlyTools(nil) {
		t.Fatal("no tools is not read-only")
	}
	if !IsReadOnlyTools([]string{"Read", "Grep", "Glob"}) {
		t.Fatal("read-only tools rejected")
	}
	if IsReadOnlyTools([]string{"Read", "Bash"}) {
		t.Fatal("Bash must not be read-only")
	}
}

func TestIsFrontierModel(t *testing.T) {
	if !IsFrontierModel("claude-sonnet-4") || !IsFrontierModel("gpt-4o") {
		t.Fatal("frontier models not detected")
	}
	if IsFrontierModel("claude-haiku-4") || IsFrontierModel("gpt-4o-mini") {
		t.Fatal("cheap models classified as frontier")
	}
}

func TestToolPath(t *testing.T) {
	if got := ToolPath(map[string]any{"path": "main.go"}); got != "main.go" {
		t.Fatalf("got %q", got)
	}
	if got := ToolPathFromJSON([]byte(`{"file_path":"x.go"}`)); got != "x.go" {
		t.Fatalf("got %q", got)
	}
	if got := ToolPathFromJSON([]byte(`not json`)); got != "" {
		t.Fatalf("got %q", got)
	}
}
