package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/layervai/qurl-integrations/shared/client"
)

// parseSlackBlocks unwraps the `blocks` array from a response_url
// payload. Returns nil when the payload carried no blocks (text-only).
func parseSlackBlocks(t *testing.T, body []byte) []any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal reply: %v body=%s", err, body)
	}
	blocks, _ := got["blocks"].([]any)
	return blocks
}

// createQurlButtonValues extracts the `value` of every "Create qURL"
// accessory button across the list blocks, in order.
func createQurlButtonValues(t *testing.T, blocks []any) []string {
	t.Helper()
	var vals []string
	for _, b := range blocks {
		block, _ := b.(map[string]any)
		acc, ok := block["accessory"].(map[string]any)
		if !ok {
			continue
		}
		if acc["action_id"] != listCreateQurlActionID {
			continue
		}
		v, _ := acc["value"].(string)
		vals = append(vals, v)
	}
	return vals
}

// listCreateQurlBlockActionsBody encodes a Slack block_actions
// interaction for the "Create qURL" list button — the wire shape a row
// click produces. `value` is the row's token (sigil stripped).
func listCreateQurlBlockActionsBody(t *testing.T, teamID, userID, channelID, responseURL, actionID, value string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"type":         "block_actions",
		payloadKeyTeam: map[string]any{"id": teamID},
		payloadKeyUser: map[string]any{"id": userID},
		"channel":      map[string]any{"id": channelID},
		"trigger_id":   "trigger_test",
		"response_url": responseURL,
		"actions": []map[string]any{
			{"action_id": actionID, "block_id": "row_block", "value": value},
		},
	})
	if err != nil {
		t.Fatalf("marshal block_actions payload: %v", err)
	}
	return url.Values{"payload": {string(payload)}}.Encode()
}

// TestHandleList_RendersCreateQurlButtons fences the interactive list:
// every resource with a `$<token>` renders a "Create qURL" accessory button
// valued by that token, tokenless rows get NO button, and the plain-text
// fallback still carries the complete listing for notifications /
// accessibility.
func TestHandleList_RendersCreateQurlButtons(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: testListResIDProdDB, testKeyType: client.ResourceTypeTunnel, testKeySlug: testListAliasProdDB},
			{testKeyResourceID: testListResIDURLDocs, testKeyType: client.ResourceTypeURL, fAttrAlias: testListAliasDocs, testKeyTargetURL: testListURLDocs},
			{testKeyResourceID: "r_stage_db_bb", testKeyType: client.ResourceTypeTunnel, testKeySlug: "stage-db"},
			// Slug-less, alias-less tunnel: no `$<token>` → no button.
			{testKeyResourceID: "r_noslug0001", testKeyType: client.ResourceTypeTunnel},
		}, "", false)
	})
	// Expose every row to C_test (incl. the slug-less row, so its "no ID" line
	// still renders) — /qurl list is channel-scoped.
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", testListResIDProdDB, testListResIDURLDocs, "r_stage_db_bb", "r_noslug0001")
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	body := inv.captured.waitForBody(t, 2*time.Second)

	blocks := parseSlackBlocks(t, body)
	if len(blocks) == 0 {
		t.Fatalf("list response carried no blocks: %s", body)
	}
	vals := createQurlButtonValues(t, blocks)
	// Rows sort by token, with the tokenless row last.
	wantVals := []string{testListAliasDocs, testListAliasProdDB, "stage-db"}
	if len(vals) != len(wantVals) {
		t.Fatalf("Create qURL button values = %v, want %v", vals, wantVals)
	}
	for i := range wantVals {
		if vals[i] != wantVals[i] {
			t.Errorf("button[%d] value = %q, want %q (all: %v)", i, vals[i], wantVals[i], vals)
		}
	}

	// Text fallback still lists every resource, including the buttonless
	// slug-less row, plus the qURL creation guidance.
	fallback := parseSlackText(t, body)
	for _, want := range []string{"`$docs`", "`$prod-db`", "`$stage-db`", "no ID", testListGetCommand, "create a qURL link"} {
		if !strings.Contains(fallback, want) {
			t.Errorf("text fallback missing %q: %q", want, fallback)
		}
	}
}

// TestHandleList_DuplicateURLResourceAliasesRenderButtonless keeps ambiguous
// URL resource aliases from producing identical Create buttons. A channel alias
// can still disambiguate a row; without one, the shared resource alias is shown
// as admin-actionable context rather than a mintable token.
func TestHandleList_DuplicateURLResourceAliasesRenderButtonless(t *testing.T) {
	const (
		firstID  = "r_url_docs_first"
		secondID = "r_url_docs_second"
	)
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: firstID, testKeyType: client.ResourceTypeURL, fAttrAlias: testListAliasDocs, testKeyTargetURL: testListURLFirst, testKeyStatus: client.StatusActive},
			{testKeyResourceID: secondID, testKeyType: client.ResourceTypeURL, fAttrAlias: testListAliasDocs, testKeyTargetURL: testListURLSecond, testKeyStatus: client.StatusActive},
		}, "", false)
	})
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", firstID, secondID)
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	body := inv.captured.waitForBody(t, 2*time.Second)
	if vals := createQurlButtonValues(t, parseSlackBlocks(t, body)); len(vals) != 0 {
		t.Fatalf("duplicate URL aliases should not render Create buttons; got %v", vals)
	}
	fallback := parseSlackText(t, body)
	for _, want := range []string{"alias `$docs` is ambiguous here", firstID, secondID} {
		if !strings.Contains(fallback, want) {
			t.Errorf("text fallback missing %q: %q", want, fallback)
		}
	}
	if strings.Contains(fallback, testListURLFirst) || strings.Contains(fallback, testListURLSecond) {
		t.Errorf("duplicate URL alias rendered target URL in list fallback: %q", fallback)
	}
	if strings.Contains(fallback, "• `$docs`") {
		t.Errorf("duplicate URL alias rendered as a mintable token: %q", fallback)
	}
}

// TestHandleList_URLResourceAliasShadowedByChannelAliasRendersButtonless
// covers the other ambiguous-token path: `/qurl get $docs` resolves channel
// aliases before listed resource aliases, so a URL row whose intrinsic alias is
// already bound to another resource in this channel must not render a `$docs`
// Create button that would mint the other row.
func TestHandleList_URLResourceAliasShadowedByChannelAliasRendersButtonless(t *testing.T) {
	const (
		urlID    = "r_url_docs_shadowed"
		tunnelID = "r_tunnel_docs_binding"
	)
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.seedPolicySet(t, testAdminTeamID, "C_test", testListAliasDocs, []string{tunnelID, urlID})
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: urlID, testKeyType: client.ResourceTypeURL, fAttrAlias: testListAliasDocs, testKeyTargetURL: testListURLDocs, testKeyStatus: client.StatusActive},
			{testKeyResourceID: tunnelID, testKeyType: client.ResourceTypeTunnel, testKeySlug: testListSlugOpsTunnel, testKeyStatus: client.StatusActive},
		}, "", false)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	body := inv.captured.waitForBody(t, 2*time.Second)
	if vals := createQurlButtonValues(t, parseSlackBlocks(t, body)); len(vals) != 1 || vals[0] != testListSlugOpsTunnel {
		t.Fatalf("button values = %v, want only the tunnel token", vals)
	}
	fallback := parseSlackText(t, body)
	if !strings.Contains(fallback, "alias `$docs` is ambiguous here") {
		t.Errorf("text fallback missing shadowed-alias hint: %q", fallback)
	}
	if strings.Contains(fallback, "`$docs` →") {
		t.Errorf("shadowed URL alias rendered as a mintable token: %q", fallback)
	}
}

// TestHandleList_URLResourceAliasShadowedByTunnelSlugRendersButtonless
// keeps list/get honest when a URL resource alias matches a tunnel slug:
// `/qurl get $docs` tries the allowed tunnel slug before the listed resource
// alias fallback, so the URL row must not advertise a `$docs` button.
func TestHandleList_URLResourceAliasShadowedByTunnelSlugRendersButtonless(t *testing.T) {
	const (
		urlID    = "r_url_docs_slug"
		tunnelID = "r_tunnel_docs_slug"
	)
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", tunnelID, urlID)
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: urlID, testKeyType: client.ResourceTypeURL, fAttrAlias: testListAliasDocs, testKeyTargetURL: testListURLDocs, testKeyStatus: client.StatusActive},
			{testKeyResourceID: tunnelID, testKeyType: client.ResourceTypeTunnel, testKeySlug: testListAliasDocs, testKeyStatus: client.StatusActive},
		}, "", false)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	body := inv.captured.waitForBody(t, 2*time.Second)
	if vals := createQurlButtonValues(t, parseSlackBlocks(t, body)); len(vals) != 1 || vals[0] != testListAliasDocs {
		t.Fatalf("button values = %v, want only the tunnel slug token", vals)
	}
	fallback := parseSlackText(t, body)
	if !strings.Contains(fallback, "alias `$docs` is ambiguous here") {
		t.Errorf("text fallback missing tunnel-slug shadow hint: %q", fallback)
	}
	if strings.Contains(fallback, "`$docs` →") {
		t.Errorf("shadowed URL alias rendered as a mintable token: %q", fallback)
	}
}

// TestHandleBlockActions_CreateQurlMints fences the button click: a
// block_actions interaction for the "Create qURL" button acks 200 with
// an empty body and mints a one-time qURL for the row's tunnel via the
// same pipeline as `/qurl get $<slug>`, delivering the link to the
// interaction's response_url.
func TestHandleBlockActions_CreateQurlMints(t *testing.T) {
	ts := newAdminTestServers(t)
	// Bind $prod-db → r_prod_db in C_test so the token resolves, exactly
	// as the typed `/qurl get $prod-db` happy path does.
	ts.seedPolicySet(t, testAdminTeamID, "C_test", "prod-db", []string{testResourceIDFix})
	ts.addCustomer(http.MethodGet, "/v1/me/access-rules", func(http.ResponseWriter, *http.Request) {
		t.Error("the Get button read the access rules")
	})
	var mint map[string]any
	ts.addCustomer("POST", mintByTestResourcePath, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&mint); err != nil {
			t.Errorf("decode mint body: %v", err)
		}
		writeCreateFixture(t, w, "https://qurl.link/btn", testResourceIDFix)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, listCreateQurlActionID, "prod-db")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", w.Code, w.Body.String())
	}
	if strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("block_actions ack = %q, want empty JSON object", w.Body.String())
	}

	async := parseSlackText(t, inv.captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(async, "https://qurl.link/btn") {
		t.Errorf("async reply missing minted link: %q", async)
	}
	if !strings.Contains(async, "one-time use") {
		t.Errorf("async reply missing one-time-use note: %q", async)
	}
	// The button takes no rule, so it keeps the default limits.
	if mint["one_time_use"] != true || mint["expires_in"] != resourceLinkExpiry || mint["max_sessions"] != float64(resourceMaxSessions) {
		t.Errorf("mint body = %v, want the default one-time limits", mint)
	}
}

// TestHandleBlockActions_UnparseableTokenRejected fences the
// defense-in-depth re-validation: a button value that our renderer would
// never emit (here, uppercase + spaces) fails parseAliasToken the same
// way a typed token would, so the click is rejected with the
// "couldn't process" copy and never reaches the mint.
func TestHandleBlockActions_UnparseableTokenRejected(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedPolicySet(t, testAdminTeamID, "C_test", "prod-db", []string{testResourceIDFix})
	var mintHits atomic.Int32
	ts.addCustomer("POST", mintByTestResourcePath, func(w http.ResponseWriter, _ *http.Request) {
		mintHits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, listCreateQurlActionID, "Not A Token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))

	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("ack = %d %q, want 200 and {}", w.Code, w.Body.String())
	}
	async := parseSlackText(t, inv.captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(async, "Couldn't process") {
		t.Errorf("async reply missing rejection copy: %q", async)
	}
	if mintHits.Load() != 0 {
		t.Errorf("mint reached for an unparseable token (hits = %d)", mintHits.Load())
	}
}

// TestHandleBlockActions_NotAllowedNonAdmin fences the headline security
// property at the button boundary: clicking "Create qURL" cannot mint a
// tunnel the user couldn't already mint by typing the command. A
// non-admin clicks the button for a slug whose resource isn't in this
// channel's allow-set; the button routes through the same
// resolveTokenForGet → resourceAllowedForUser gate as `/qurl get`, so it
// gets the anti-enumeration "not configured for this channel" copy, the
// resolved resource_id never leaks, and the mint never runs. Mirrors
// TestHandleGet_DollarSlugNotAllowedNonAdmin on the interaction path.
func TestHandleBlockActions_NotAllowedNonAdmin(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedNonAdmin(t)
	ts.seedPolicySet(t, testAdminTeamID, "C_test", "", []string{"r_other_alloc"})
	addTunnelSlugResource(t, ts)
	var mintHits atomic.Int32
	ts.addCustomer("POST", mintByTestResourcePath, func(w http.ResponseWriter, _ *http.Request) {
		mintHits.Add(1)
		writeCreateFixture(t, w, "https://qurl.link/should-not", testResourceIDFix)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, listCreateQurlActionID, testTunnelSlug)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))

	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("ack = %d %q, want 200 and {}", w.Code, w.Body.String())
	}
	async := parseSlackText(t, inv.captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(async, "`$"+testTunnelSlug+"` is not configured for this channel") {
		t.Errorf("button bypassed channel authorization — missing not-configured copy: %q", async)
	}
	if strings.Contains(async, testResourceIDFix) {
		t.Errorf("resolved resource_id leaked in rejection message: %q", async)
	}
	if mintHits.Load() != 0 {
		t.Errorf("button minted a tunnel not allowed in this channel (hits = %d)", mintHits.Load())
	}
}

// TestHandleList_OverflowDegradesToText fences the block-ceiling guard:
// a tunnel set larger than listCreateButtonMaxRows renders as plain text
// (no blocks) so every tunnel still shows — rather than a >50-block
// message Slack would reject. Locks the cap so a future bump that would
// breach the ceiling fails here.
func TestHandleList_OverflowDegradesToText(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	n := listCreateButtonMaxRows + 1 // one past the cap → text-only path
	resources := make([]map[string]any, 0, n)
	rids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		rid := fmt.Sprintf("r_tun_%03d", i)
		rids = append(rids, rid)
		resources = append(resources, map[string]any{
			testKeyResourceID: rid,
			testKeyType:       client.ResourceTypeTunnel,
			testKeySlug:       fmt.Sprintf("tun-%03d", i),
		})
	}
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, resources, "", false)
	})
	// All protected in C_test so the full set reaches the block-ceiling guard.
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", rids...)
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	body := inv.captured.waitForBody(t, 2*time.Second)
	if blocks := parseSlackBlocks(t, body); blocks != nil {
		t.Errorf("expected text-only fallback past the button cap, got %d blocks", len(blocks))
	}
	text := parseSlackText(t, body)
	// First and last rows both present → the text path truncates nothing.
	for _, want := range []string{"`$tun-000`", fmt.Sprintf("`$tun-%03d`", n-1), testListGetCommand} {
		if !strings.Contains(text, want) {
			t.Errorf("text fallback missing %q", want)
		}
	}
}

// TestHandleBlockActions_UnknownActionIgnored fences the routing: a
// block_actions payload whose action_id we don't recognize is acked 200
// (so Slack doesn't error the user) and never reaches the mint.
func TestHandleBlockActions_UnknownActionIgnored(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedPolicySet(t, testAdminTeamID, "C_test", "prod-db", []string{testResourceIDFix})
	var mintHits atomic.Int32
	ts.addCustomer("POST", mintByTestResourcePath, func(w http.ResponseWriter, _ *http.Request) {
		mintHits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, "some_other_button", "prod-db")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))

	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("unknown-action ack = %d %q, want 200 and {}", w.Code, w.Body.String())
	}
	// No async worker is started for an unmatched action; the brief wait
	// gives a (buggy) one a chance to fire so the negative assertion bites.
	time.Sleep(50 * time.Millisecond)
	if mintHits.Load() != 0 {
		t.Errorf("mint reached for an unrecognized action (hits = %d)", mintHits.Load())
	}
}

// TestHandleBlockActions_EnterPortalNoOp fences the Enter Portal URL button: a
// click on a minted qURL's link button is acked 200 (Slack shows no error) and,
// unlike an unrecognized button, is routed to an EXPLICIT no-op that does NOT
// emit the "no recognized action" breadcrumb — the click opens the qURL in the
// browser directly, so there is no server work, and keeping that Info log off the
// primary CTA reserves it for a button genuinely rendered but never wired. The
// mint is never reached.
//
// Reads the breadcrumb off the process-global slog default, so it swaps the
// default to a buffer and restores it in cleanup. Safe from cross-test
// interference: the test is non-parallel (newAdminTestHandler calls t.Setenv,
// which makes a later t.Parallel panic), so Go runs it in the sequential phase
// where no other test executes concurrently — the swap window can't overlap a
// parallel test reading the default. Race-safe too: the no-op path is synchronous
// (spawns no worker), so the buffer is only ever touched on this goroutine.
func TestHandleBlockActions_EnterPortalNoOp(t *testing.T) {
	// The link-site unlock button of a CRID entry reply is the same kind of URL button.
	for _, actionID := range []string{enterPortalActionID, linkSiteAccessActionID} {
		t.Run(actionID, func(t *testing.T) {
			logs := captureDefaultSlog(t)

			ts := newAdminTestServers(t)
			var mintHits atomic.Int32
			ts.addCustomer("POST", mintByTestResourcePath, func(w http.ResponseWriter, _ *http.Request) {
				mintHits.Add(1)
				w.WriteHeader(http.StatusOK)
			})
			h := newAdminTestHandler(t, ts)
			inv := newAdminSlashInvoker(t, h)

			// A URL button carries no value; the empty value is irrelevant — the no-op
			// branch matches on action_id and returns before reading it.
			body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, actionID, "")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))

			if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
				t.Fatalf("URL button ack = %d %q, want 200 and {}", w.Code, w.Body.String())
			}
			if logs.contains("no recognized action") {
				t.Fatal("URL button click must not fire the unrecognized-action breadcrumb")
			}
			// No async worker is started for the no-op; the brief wait gives a (buggy)
			// one a chance to fire so the negative assertion bites.
			time.Sleep(50 * time.Millisecond)
			if mintHits.Load() != 0 {
				t.Errorf("URL button no-op must not reach the mint (hits = %d)", mintHits.Load())
			}
		})
	}
}

// primaryCreateButtonPresent reports whether any "Create qURL" button across
// the list blocks — whether a section accessory or an actions-block element —
// carries Slack's primary (filled) style.
func primaryCreateButtonPresent(blocks []any) bool {
	isPrimaryCreate := func(el map[string]any) bool {
		return el["action_id"] == listCreateQurlActionID && el["style"] == "primary"
	}
	for _, b := range blocks {
		block, _ := b.(map[string]any)
		if acc, ok := block["accessory"].(map[string]any); ok && isPrimaryCreate(acc) {
			return true
		}
		if block["type"] == blockKitTypeActions {
			els, _ := block[blockKitFieldElements].([]any)
			for _, e := range els {
				if el, ok := e.(map[string]any); ok && isPrimaryCreate(el) {
					return true
				}
			}
		}
	}
	return false
}

// TestHandleList_PolishedDesignMarkers fences the /qurl list visual redesign on
// a create-only (non-admin) list: a `header` block titles the list, each row's
// section uses the bold multi-line `*$id*` layout, and the lone Create qURL
// button is the DEFAULT style — not primary, since it has no Edit to outrank.
func TestHandleList_PolishedDesignMarkers(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	// `/qurl list` is channel-scoped: a tunnel renders only where it's exposed.
	// Expose prod-db to the invoker's default channel (C_test) so the design
	// markers below are exercised on a rendered row rather than the empty state.
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", testListResIDProdDB)
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: testListResIDProdDB, testKeyType: client.ResourceTypeTunnel, testKeySlug: testListAliasProdDB, testKeyDescription: "Prod database"},
		}, "", false)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status != 200")
	}
	body := inv.captured.waitForBody(t, 2*time.Second)
	blocks := parseSlackBlocks(t, body)
	if len(blocks) == 0 {
		t.Fatalf("list response carried no blocks: %s", body)
	}

	// First block is a header titling the list.
	head, _ := blocks[0].(map[string]any)
	if head["type"] != "header" {
		t.Fatalf("first block type = %v, want header; blocks=%v", head["type"], blocks)
	}
	if txt, _ := head["text"].(map[string]any); txt["type"] != "plain_text" || !strings.Contains(fmt.Sprint(txt["text"]), "Protected Resources") {
		t.Errorf("header text = %v, want plain_text containing the list title", head["text"])
	}

	// The row section uses the bold multi-line layout, not the bullet line.
	if !strings.Contains(string(body), "*`$prod-db`*") {
		t.Errorf("row section missing bold `*$id*` layout: %s", body)
	}

	// A create-only row's Create button is present but NOT primary (no Edit to
	// outrank — see [TestHandleList_PrimaryCreateScopedToAdminRows]).
	if vals := createQurlButtonValues(t, blocks); len(vals) != 1 {
		t.Errorf("Create qURL accessory missing on create-only row: %v", vals)
	}
	if primaryCreateButtonPresent(blocks) {
		t.Errorf("lone Create qURL should be default style, not primary; blocks=%v", blocks)
	}
}

// TestHandleList_PrimaryCreateScopedToAdminRows fences that the primary (filled)
// Create button is reserved for rows that ALSO carry an Edit button — where it
// expresses the Create-over-Edit hierarchy. An admin (edit-wired) row gets the
// primary Create; the same row with the modal opener dropped (create-only) gets
// a default-style Create.
func TestHandleList_PrimaryCreateScopedToAdminRows(t *testing.T) {
	t.Run("admin row pairs primary Create with Edit", func(t *testing.T) {
		h, _ := editableListHandler(t)
		inv := newAdminSlashInvoker(t, h)
		if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
			t.Fatalf("status != 200")
		}
		blocks := parseSlackBlocks(t, inv.captured.waitForBody(t, 2*time.Second))
		if len(editButtonValues(t, blocks)) != 1 {
			t.Fatalf("expected an Edit button on the admin row; blocks=%v", blocks)
		}
		if !primaryCreateButtonPresent(blocks) {
			t.Errorf("Create qURL beside Edit should be primary; blocks=%v", blocks)
		}
	})
	t.Run("create-only row uses default Create", func(t *testing.T) {
		h, _ := editableListHandler(t)
		h.cfg.OpenView = nil // drop the modal opener → no Edit → create-only row
		inv := newAdminSlashInvoker(t, h)
		if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
			t.Fatalf("status != 200")
		}
		blocks := parseSlackBlocks(t, inv.captured.waitForBody(t, 2*time.Second))
		if primaryCreateButtonPresent(blocks) {
			t.Errorf("lone Create qURL should be default style, not primary; blocks=%v", blocks)
		}
		if vals := createQurlButtonValues(t, blocks); len(vals) != 1 {
			t.Errorf("Create qURL accessory missing on create-only row: %v", vals)
		}
	})
}

func TestHandleList_TunnelTokenShadowedByChannelAlias(t *testing.T) {
	const slugID, boundID = "r_slug_docs", "r_bound_docs"
	for _, tc := range []struct {
		name      string
		alternate bool
	}{{"no safe alias", false}, {"safe alternate alias", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newAdminTestServers(t)
			ts.seedAdmin(t)
			bindings := map[string]string{"docs": boundID}
			if tc.alternate {
				bindings["kb"] = slugID
			}
			policy := seedChannelPolicySet(testAdminTeamID, "C_test", "", []string{slugID, boundID})
			policy[fAttrAliasBindings] = seedChannelPolicyAliasBindings(testAdminTeamID, "C_test", bindings)[fAttrAliasBindings]
			ts.ddb.seedItem(t, ts.tableNames.channelPolicy, policy)
			ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
				writeResourceListFixture(t, w, []map[string]any{
					{testKeyResourceID: slugID, testKeyType: client.ResourceTypeTunnel, testKeySlug: "docs", testKeyDescription: "Original tunnel"},
					{testKeyResourceID: boundID, testKeyType: client.ResourceTypeTunnel, testKeyDescription: "Channel alias target"},
				}, "", false)
			})
			h := newAdminTestHandler(t, ts)
			inv := newAdminSlashInvoker(t, h)
			if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
				t.Fatal(status)
			}
			body := inv.captured.waitForBody(t, 2*time.Second)
			values := createQurlButtonValues(t, parseSlackBlocks(t, body))
			want := []string{"docs"}
			if tc.alternate {
				want = append(want, "kb")
			}
			if fmt.Sprint(values) != fmt.Sprint(want) {
				t.Fatalf("buttons=%v, want %v", values, want)
			}
			for _, token := range values {
				got, err := h.resolveTokenForGet(t.Context(), slog.Default(), testAdminTeamID, "C_test", testAdminUserID, token)
				expected := boundID
				if token == "kb" {
					expected = slugID
				}
				if err != nil || got != expected {
					t.Fatalf("get %s = %s, %v; want %s", token, got, err, expected)
				}
			}
			for _, rawBlock := range parseSlackBlocks(t, body) {
				block, _ := rawBlock.(map[string]any)
				text, _ := block["text"].(map[string]any)
				value, _ := text["text"].(string)
				if strings.Contains(value, "Original tunnel") && (strings.Contains(value, "*`$docs`*") || !strings.Contains(value, "cannot select this resource here")) {
					t.Fatalf("section advertises the shadowed token: %s", value)
				}
			}
			fallback := parseSlackText(t, body)
			if !strings.Contains(fallback, "cannot select this resource here") {
				t.Fatalf("missing collision guidance: %s", fallback)
			}
			if strings.Contains(fallback, "• `$docs` — Original tunnel") {
				t.Fatalf("fallback advertises shadowed tunnel: %s", fallback)
			}
		})
	}
}

func TestHandleList_AliasSnapshotFailureDoesNotAdvertiseTokens(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", testListResIDProdDB)
	var listCalls atomic.Int32
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		listCalls.Add(1)
		writeResourceListFixture(t, w, []map[string]any{{testKeyResourceID: testListResIDProdDB, testKeyType: client.ResourceTypeTunnel, testKeySlug: "docs"}}, "", false)
	})
	// Let the scope read succeed, then fail the alias snapshot read.
	ts.ddb.SetGetItemErrAfter(ts.tableNames.channelPolicy, 1, errors.New("alias snapshot unavailable"))
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)
	_, _, reply := inv.invokeAdminAsync("list", testAdminTeamID, testAdminUserID)
	if listCalls.Load() != 1 {
		t.Fatalf("scope failed before resource listing: calls=%d", listCalls.Load())
	}
	if !strings.Contains(reply, serviceUnreachableMessage) {
		t.Fatalf("unverified alias snapshot rendered: %s", reply)
	}
}
