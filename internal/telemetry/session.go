package telemetry

import (
	"regexp"
	"strings"
)

var embeddedSessionID = regexp.MustCompile(`(?i)(?:^|[,{[[:space:]])["']?session_id["']?\s*:\s*["']([^"'\s,}]+)`)

// NormalizeSessionID extracts a stable session key from Claude Code's
// serialized metadata.user_id and trims empty identifiers.
func NormalizeSessionID(raw string) string {
	id := strings.TrimSpace(raw)
	if match := embeddedSessionID.FindStringSubmatch(id); len(match) == 2 {
		id = strings.TrimSpace(match[1])
	}
	if id == "" {
		return unknownSession
	}
	return id
}
