package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
)

// readOnlyTools is the set of tool names considered side-effect free.
var readOnlyTools = map[string]struct{}{
	"Read": {}, "read": {},
	"Grep": {}, "grep": {},
	"Glob": {}, "glob": {},
	"LS": {}, "ls": {},
	"List": {}, "list": {},
	"Search": {}, "search": {},
}

// IsReadOnlyTools reports whether every invoked tool is side-effect free.
// A turn with no tools is not read-only: it still produced model output.
func IsReadOnlyTools(names []string) bool {
	if len(names) == 0 {
		return false
	}
	for _, n := range names {
		if _, ok := readOnlyTools[n]; !ok {
			return false
		}
	}
	return true
}

// IsFrontierModel reports whether a model name looks like a premium tier.
func IsFrontierModel(model string) bool {
	m := strings.ToLower(model)
	if strings.Contains(m, "mini") || strings.Contains(m, "haiku") {
		return false
	}
	return strings.Contains(m, "opus") ||
		strings.Contains(m, "sonnet") ||
		strings.Contains(m, "gpt-5") ||
		strings.Contains(m, "o3") ||
		strings.Contains(m, "gpt-4")
}

// ToolPath extracts a filesystem target from tool arguments, if present.
func ToolPath(input map[string]any) string {
	for _, key := range []string{"path", "file", "filename", "target", "file_path"} {
		if v, ok := input[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// HashToolPath replaces a filesystem target with a stable, non-reversible
// identifier before a turn record is persisted or displayed.
func HashToolPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	h := sha256.Sum256([]byte(filepath.Clean(path)))
	return "sha256:" + hex.EncodeToString(h[:])
}

// ToolPathFromJSON extracts a filesystem target from raw tool arguments.
func ToolPathFromJSON(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		return ""
	}
	return ToolPath(input)
}
