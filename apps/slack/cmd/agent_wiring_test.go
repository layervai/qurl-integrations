package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/layervai/qurl-integrations/apps/slack/internal/slackdata"
)

func TestBuildAgentLLMDarkUnlessKeySet(t *testing.T) {
	cases := []struct {
		name    string
		key     string
		wantNil bool
	}{
		{name: "unset", key: "", wantNil: true},
		{name: "whitespace only", key: "   ", wantNil: true},
		{name: "present", key: "sk-ant-test", wantNil: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_API_KEY", tc.key)
			llm := buildAgentLLM()
			if (llm == nil) != tc.wantNil {
				t.Fatalf("buildAgentLLM() nil=%v, want nil=%v", llm == nil, tc.wantNil)
			}
		})
	}
}

func TestBuildAgentStoreDarkWhenTableUnset(t *testing.T) {
	t.Setenv(slackdata.EnvAgentStateTable, "")
	if store := buildAgentStore(context.Background()); store != nil {
		t.Fatalf("buildAgentStore() = %v, want nil when table unset", store)
	}
}

func TestBuildAgentStoreWiredWhenTableSet(t *testing.T) {
	// LoadDefaultConfig resolves region/credentials lazily, so this stays offline.
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv(slackdata.EnvAgentStateTable, "qurl-agent-state-test")
	store := buildAgentStore(context.Background())
	if store == nil {
		t.Fatal("buildAgentStore() = nil, want a store when table is set")
		return
	}
	if store.TableName != "qurl-agent-state-test" {
		t.Fatalf("store.TableName = %q, want qurl-agent-state-test", store.TableName)
	}
}

func TestReadAgentKillSwitch(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{name: "unset is not disabled", val: "", want: false},
		{name: "true disables", val: "true", want: true},
		{name: "1 disables", val: "1", want: true},
		{name: "false does not disable", val: "false", want: false},
		{name: "0 does not disable", val: "0", want: false},
		// Fail-safe: an unparseable value must DISABLE, never silently enable.
		{name: "garbage fails safe to disabled", val: "disable", want: true},
		{name: "yes fails safe to disabled", val: "yes", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("QURL_AGENT_DISABLED", tc.val)
			if got := readAgentKillSwitch(); got != tc.want {
				t.Fatalf("readAgentKillSwitch(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

// captureSlog redirects the default slog logger to a buffer for the duration of
// the test and returns a function that yields the captured JSON log lines.
func captureSlog(t *testing.T) func() []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func() []map[string]any {
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("unmarshal log line %q: %v", line, err)
			}
			out = append(out, rec)
		}
		return out
	}
}

func TestLogAgentSurfaceState(t *testing.T) {
	cases := []struct {
		name          string
		llm           bool
		store         bool
		post          bool
		killed        bool
		wantLevel     string
		wantSubstr    string
		wantMissing   string // when set, asserts the "missing" attribute contains it
		wantNoMissing bool
	}{
		{name: "live", llm: true, store: true, post: true, wantLevel: "INFO", wantSubstr: "LIVE", wantNoMissing: true},
		{name: "killed", llm: true, store: true, post: true, killed: true, wantLevel: "WARN", wantSubstr: "kill switch", wantNoMissing: true},
		{name: "fully dark", post: true, wantLevel: "INFO", wantSubstr: "no agent seams", wantNoMissing: true},
		{name: "partial: store missing", llm: true, post: true, wantLevel: "WARN", wantSubstr: "partially configured", wantMissing: slackdata.EnvAgentStateTable},
		{name: "partial: llm missing", store: true, post: true, wantLevel: "WARN", wantSubstr: "partially configured", wantMissing: "ANTHROPIC_API_KEY"},
		// PostMessage is wired unconditionally today, but the LIVE claim must still
		// require it: LLM+Store set with PostMessage nil is partial, not LIVE.
		{name: "partial: postmessage missing", llm: true, store: true, wantLevel: "WARN", wantSubstr: "partially configured", wantMissing: "PostMessage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlog(t)
			// confirmFlag stays false here, so only the read-only line is emitted.
			logAgentSurfaceState(agentSurfaceState{llmWired: tc.llm, storeWired: tc.store, postWired: tc.post, killed: tc.killed})
			records := logs()
			if len(records) != 1 {
				t.Fatalf("got %d log records, want 1: %v", len(records), records)
			}
			rec := records[0]
			if rec["level"] != tc.wantLevel {
				t.Fatalf("level = %v, want %v", rec["level"], tc.wantLevel)
			}
			if msg, _ := rec["msg"].(string); !strings.Contains(msg, tc.wantSubstr) {
				t.Fatalf("msg = %q, want substring %q", msg, tc.wantSubstr)
			}
			missing, hasMissing := rec["missing"].(string)
			if tc.wantNoMissing && hasMissing {
				t.Fatalf("unexpected missing attribute %q", missing)
			}
			if tc.wantMissing != "" && !strings.Contains(missing, tc.wantMissing) {
				t.Fatalf("missing = %q, want substring %q", missing, tc.wantMissing)
			}
		})
	}
}

func TestReadAgentConfirmEnabled(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{name: "unset is off", val: "", want: false},
		{name: "true enables", val: "true", want: true},
		{name: "1 enables", val: "1", want: true},
		{name: "false stays off", val: "false", want: false},
		{name: "0 stays off", val: "0", want: false},
		// Fail-safe: an unparseable value must stay OFF, never silently enable mutations.
		{name: "garbage fails safe to off", val: "enable", want: false},
		{name: "yes fails safe to off", val: "yes", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("QURL_AGENT_CONFIRM_ENABLED", tc.val)
			if got := readAgentConfirmEnabled(); got != tc.want {
				t.Fatalf("readAgentConfirmEnabled(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestLogAgentSurfaceState_ExclusiveAcksWarnsWhenAssistantThreadsUnwired(t *testing.T) {
	wired := agentSurfaceState{llmWired: true, storeWired: true, postWired: true, assistantThreadsWired: true, exclusiveAcksFlag: true}
	cases := []struct {
		name     string
		state    agentSurfaceState
		wantWarn bool
	}{
		{name: "exclusive with assistant threads", state: wired},
		{name: "exclusive without assistant threads", state: with(wired, func(s *agentSurfaceState) { s.assistantThreadsWired = false }), wantWarn: true},
		{name: "default without assistant threads", state: with(wired, func(s *agentSurfaceState) { s.exclusiveAcksFlag = false; s.assistantThreadsWired = false })},
		{name: "killed suppresses exclusive warning", state: with(wired, func(s *agentSurfaceState) { s.killed = true; s.assistantThreadsWired = false })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlog(t)
			logAgentSurfaceState(tc.state)
			var found bool
			for _, rec := range logs() {
				msg, _ := rec["msg"].(string)
				if strings.Contains(msg, "QURL_AGENT_SURFACE_EXCLUSIVE_ACKS is set but AssistantThreads is not wired") {
					found = true
					if rec["level"] != "WARN" {
						t.Fatalf("warning level = %v, want WARN", rec["level"])
					}
				}
			}
			if found != tc.wantWarn {
				t.Fatalf("exclusive ack wiring warning found = %v, want %v; records=%v", found, tc.wantWarn, logs())
			}
		})
	}
}

func TestReadAgentSurfaceExclusiveAcks(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{name: "unset is off until pane smoke", val: "", want: false},
		{name: "true enables", val: "true", want: true},
		{name: "1 enables", val: "1", want: true},
		{name: "false stays off", val: "false", want: false},
		{name: "0 stays off", val: "0", want: false},
		// Fail-safe: a typo must keep the pre-pane reaction fallback, not remove it.
		{name: "garbage fails safe to off", val: "enable", want: false},
		{name: "yes fails safe to off", val: "yes", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("QURL_AGENT_SURFACE_EXCLUSIVE_ACKS", tc.val)
			if got := readAgentSurfaceExclusiveAcks(); got != tc.want {
				t.Fatalf("readAgentSurfaceExclusiveAcks(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestReadAgentDefaultEnabled(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{name: "unset is off (staged rollout)", val: "", want: false},
		{name: "true enables the GA default", val: "true", want: true},
		{name: "1 enables", val: "1", want: true},
		{name: "false stays off", val: "false", want: false},
		{name: "0 stays off", val: "0", want: false},
		// Fail-safe: an unparseable value must stay OFF, never silently turn the
		// surface on for every workspace at once.
		{name: "garbage fails safe to off", val: "enable", want: false},
		{name: "yes fails safe to off", val: "yes", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("QURL_AGENT_DEFAULT_ENABLED", tc.val)
			if got := readAgentDefaultEnabled(); got != tc.want {
				t.Fatalf("readAgentDefaultEnabled(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestReadSlackRateLimitEnabled(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{name: "unset is off for sandbox", val: "", want: false},
		{name: "true enables", val: "true", want: true},
		{name: "1 enables", val: "1", want: true},
		{name: "false stays off", val: "false", want: false},
		{name: "0 stays off", val: "0", want: false},
		{name: "garbage fails safe to off", val: "enable", want: false},
		{name: "yes fails safe to off", val: "yes", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envSlackRateLimitEnabled, tc.val)
			if got := readSlackRateLimitEnabled(); got != tc.want {
				t.Fatalf("readSlackRateLimitEnabled(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestReadAgentMaxTurns(t *testing.T) {
	cases := []struct {
		name string
		env  string
		val  string
		read func() int
		want int
	}{
		{"per-user unset → default backstop", "QURL_AGENT_MAX_TURNS_PER_USER_PER_HOUR", "", readAgentMaxTurnsPerUser, defaultAgentMaxTurnsPerUser},
		{"per-user explicit", "QURL_AGENT_MAX_TURNS_PER_USER_PER_HOUR", "5", readAgentMaxTurnsPerUser, 5},
		// An explicit 0 is honored as "unlimited" — distinct from absent (which gets
		// the conservative default).
		{"per-user 0 = unlimited", "QURL_AGENT_MAX_TURNS_PER_USER_PER_HOUR", "0", readAgentMaxTurnsPerUser, 0},
		// Fail-safe: a typo'd or negative cap falls back to the backstop, never to
		// "unlimited" by accident.
		{"per-user malformed → default", "QURL_AGENT_MAX_TURNS_PER_USER_PER_HOUR", "lots", readAgentMaxTurnsPerUser, defaultAgentMaxTurnsPerUser},
		{"per-user negative → default", "QURL_AGENT_MAX_TURNS_PER_USER_PER_HOUR", "-3", readAgentMaxTurnsPerUser, defaultAgentMaxTurnsPerUser},
		{"per-team unset → default backstop", "QURL_AGENT_MAX_TURNS_PER_TEAM_PER_HOUR", "", readAgentMaxTurnsPerTeam, defaultAgentMaxTurnsPerTeam},
		{"per-team explicit", "QURL_AGENT_MAX_TURNS_PER_TEAM_PER_HOUR", "150", readAgentMaxTurnsPerTeam, 150},
		{"per-team 0 = unlimited", "QURL_AGENT_MAX_TURNS_PER_TEAM_PER_HOUR", "0", readAgentMaxTurnsPerTeam, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, tc.val)
			if got := tc.read(); got != tc.want {
				t.Fatalf("%s: %s=%q → %d, want %d", tc.name, tc.env, tc.val, got, tc.want)
			}
		})
	}
}

func TestLogAgentSurfaceState_ConfirmMode(t *testing.T) {
	// The confirm/mutation line must key on the EFFECTIVE predicate
	// (Handler.agentConfirmEnabled), never the raw flag: a flag set while the surface
	// is dark must read "set but DARK", not "LIVE".
	wired := agentSurfaceState{llmWired: true, storeWired: true, postWired: true, blocksWired: true, ephemeralBlocksWired: true}
	cases := []struct {
		name        string
		state       agentSurfaceState
		wantConfirm string // substring expected in some emitted record ("" → no confirm line)
	}{
		{name: "flag off → no confirm line", state: wired, wantConfirm: ""},
		{name: "confirm live", state: with(wired, func(s *agentSurfaceState) { s.confirmFlag = true }), wantConfirm: "CONFIRM (mutation execution) is LIVE"},
		{name: "flag set but blocks unwired → dark", state: with(wired, func(s *agentSurfaceState) { s.confirmFlag = true; s.blocksWired = false }), wantConfirm: "confirm mode is DARK"},
		{name: "flag set but read-only dark → dark", state: agentSurfaceState{storeWired: true, postWired: true, blocksWired: true, confirmFlag: true}, wantConfirm: "confirm mode is DARK"},
		// Killed: only the kill-switch line; no separate confirm line (it would name the
		// seams, not the kill switch, as the blocker).
		{name: "flag set but killed → no confirm line", state: with(wired, func(s *agentSurfaceState) { s.confirmFlag = true; s.killed = true }), wantConfirm: ""},
		// CONFIRM live but the channel get-delivery seam unwired → the loud post-mint-failure warning.
		{name: "confirm live but ephemeral-blocks unwired", state: with(wired, func(s *agentSurfaceState) { s.confirmFlag = true; s.ephemeralBlocksWired = false }), wantConfirm: "channel get approvals will FAIL after minting"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlog(t)
			logAgentSurfaceState(tc.state)
			var found bool
			for _, rec := range logs() {
				if msg, _ := rec["msg"].(string); tc.wantConfirm != "" && strings.Contains(msg, tc.wantConfirm) {
					found = true
				}
				// A flag-off state must never emit ANY confirm line (LIVE or DARK).
				if tc.wantConfirm == "" {
					if msg, _ := rec["msg"].(string); strings.Contains(msg, "CONFIRM") || strings.Contains(msg, "QURL_AGENT_CONFIRM_ENABLED") {
						t.Fatalf("flag off should emit no confirm line; got %q", msg)
					}
				}
			}
			if tc.wantConfirm != "" && !found {
				t.Fatalf("expected a confirm record containing %q; records=%v", tc.wantConfirm, logs())
			}
		})
	}
}

// with returns a copy of s mutated by fn — keeps the confirm-mode cases terse.
func with(s agentSurfaceState, fn func(*agentSurfaceState)) agentSurfaceState {
	fn(&s)
	return s
}

func TestLifecycleCleanupAgentStoreReusesClientWhenAgentDisabled(t *testing.T) {
	t.Setenv("SLACK_LIFECYCLE_QUEUE_URL", "http://127.0.0.1:9/fixture.fifo")
	t.Setenv("AWS_REGION", "us-east-2")
	t.Setenv("AWS_ACCESS_KEY_ID", "synthetic")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "synthetic")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv(slackdata.EnvAgentStateTable, "agent-metadata-fixture")
	db := dynamodb.NewFromConfig(aws.Config{Region: "us-east-2"})
	admin := &slackdata.Store{Client: db}
	store, queue, err := buildLifecycleCleanup(t.Context(), admin, nil, true)
	if err != nil || queue == nil || store == nil || store.Client != db || store.TableName != "agent-metadata-fixture" {
		t.Fatalf("cleanup metadata was not wired: %v", err)
	}
	if _, _, err := buildLifecycleCleanup(t.Context(), admin, nil, false); err == nil {
		t.Fatal("enabled agent silently accepted missing store")
	}
	existing := &slackdata.AgentStore{Client: db, TableName: "existing"}
	if got, _, err := buildLifecycleCleanup(t.Context(), admin, existing, false); err != nil || got != existing {
		t.Fatal("existing agent store replaced")
	}
	if _, _, err := buildLifecycleCleanup(t.Context(), nil, existing, false); err == nil {
		t.Fatal("cleanup accepted missing admin stores")
	}
	t.Setenv(slackdata.EnvAgentStateTable, "")
	if _, _, err := buildLifecycleCleanup(t.Context(), admin, nil, true); err == nil {
		t.Fatal("disabled agent accepted missing cleanup table")
	}
}
