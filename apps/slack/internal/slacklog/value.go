package slacklog

import "strings"

// Value neutralizes CR/LF (go/log-injection). It preserves diagnostic context while preventing a
// Slack- or API-controlled value from forging a second plain-text log entry.
// Production uses the shared JSON slog handler, which also escapes control
// bytes; this remains a defense-in-depth boundary if the handler changes.
func Value(value string) string {
	value = strings.ReplaceAll(value, "\r", `\r`)
	return strings.ReplaceAll(value, "\n", `\n`)
}

// Values keeps diagnostic identifiers available for reconciliation, including
// non-standard IDs. It never changes the inputs used for queue delivery.
func Values(values []string) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = Value(value)
	}
	return result
}
