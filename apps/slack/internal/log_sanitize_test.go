package internal

import (
	"strings"
	"testing"
)

func TestSanitizeLogValueEscapesLineBreaks(t *testing.T) {
	got := sanitizeLogValue("team\r\nforged\nentry\rtail")
	if want := `team\r\nforged\nentry\rtail`; got != want {
		t.Fatalf("sanitizeLogValue() = %q, want %q", got, want)
	}
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("sanitizeLogValue() retained a line break: %q", got)
	}
}

func TestBlockActionIDsEscapeOnlyTheLogCopy(t *testing.T) {
	actions := []interactionAction{{ActionID: "open\r\nentry"}}
	got := blockActionIDs(actions)
	if len(got) != 1 || got[0] != `open\r\nentry` || actions[0].ActionID != "open\r\nentry" {
		t.Fatal("action IDs must be escaped only in the log copy")
	}
}
