package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/layervai/qurl-integrations/shared/client"
	"github.com/layervai/qurl-integrations/shared/client/clienttest"
)

// Revoke fixtures. The slug/alias is what the user types (`revoke $<alias>`);
// the resource_id is what the bot resolves it to via the seeded channel alias
// binding and then passes to DELETE /v1/resources/{id}.
const (
	testRevokeAlias      = "prod-db"
	testRevokeResourceID = "r_revoketest1"
)

// seedRevokeFixture seeds an admin workspace plus a channel alias binding
// (testRevokeAlias → testRevokeResourceID in C_test) so resolveTokenForGet
// resolves the token on the binding-hit path (no slug fallback). Returns the
// wired invoker (which holds the handler).
func seedRevokeFixture(t *testing.T, ts *adminTestServers) *adminSlashInvoker {
	t.Helper()
	ts.seedAdmin(t)
	ts.seedPolicyDualShape(t, testAdminTeamID, "C_test", testRevokeAlias, testRevokeResourceID)
	return newAdminSlashInvoker(t, newAdminTestHandler(t, ts))
}

// TestHandleRevoke_PostsConfirmButton fences the slash flow: `/qurl-admin
// revoke $<id>` resolves + authorizes the token and posts the SAME red Revoke
// button (danger + confirm dialog) the /qurl list row carries — it does NOT
// delete. The delete happens only on click (handleListRevokeClick), so both
// surfaces share one confirmation. The posted button must carry the resolved
// resource_id so the click needs no re-resolve.
func TestHandleRevoke_PostsConfirmButton(t *testing.T) {
	ts := newAdminTestServers(t)
	var hits atomic.Int32
	ts.addCustomerPrefix(http.MethodDelete, "/v1/resources/", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	inv := seedRevokeFixture(t, ts)

	inv.invokeAdmin("revoke $"+testRevokeAlias, testAdminTeamID, testAdminUserID)
	blocks := parseSlackBlocks(t, inv.captured.waitForBody(t, 2*time.Second))
	btn := findActionButton(blocks, listRevokeTunnelActionID)
	if btn == nil {
		t.Fatalf("slash revoke didn't post a Revoke button: %v", blocks)
	}
	if btn["style"] != blockKitStyleDanger {
		t.Errorf("Revoke button style = %v, want danger", btn["style"])
	}
	if _, ok := btn["confirm"].(map[string]any); !ok {
		t.Errorf("Revoke button missing confirm dialog: %v", btn)
	}
	if v, _ := btn["value"].(string); !strings.Contains(v, testRevokeResourceID) {
		t.Errorf("Revoke button value missing resolved resource_id: %q", v)
	}
	if hits.Load() != 0 {
		t.Errorf("slash revoke must NOT delete (delete is on click); DELETE hit %d times", hits.Load())
	}
}

// TestHandleRevoke_NonAdmin fences the admin-only gate: a non-admin gets the
// admin-only reply synchronously (before the ack) and no DELETE is issued.
func TestHandleRevoke_NonAdmin(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedNonAdmin(t)
	var hits atomic.Int32
	ts.addCustomerPrefix(http.MethodDelete, "/v1/resources/", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	// Sync path: the gate denies before runAsync, so the denial is in the
	// synchronous reply and no async worker spawns.
	_, reply := inv.invokeAdmin("revoke $"+testRevokeAlias, testAdminTeamID, testAdminUserID)
	if !strings.Contains(reply, "admin-only") {
		t.Errorf("reply missing admin-only fence: %q", reply)
	}
	if hits.Load() != 0 {
		t.Errorf("DELETE fired despite non-admin gate (hits = %d)", hits.Load())
	}
}

// revokeResource is the shared delete+map helper behind BOTH the /qurl list
// Revoke click and the slash confirm button — both route a confirmed click
// into it. These exercise its error mapping directly.

// newRevokeHandlerWithDeleteStatus wires a handler whose DELETE
// /v1/resources/{id} replies with the given status + body.
func newRevokeHandlerWithDeleteStatus(t *testing.T, status int, body string) *Handler {
	t.Helper()
	ts := newAdminTestServers(t)
	addRevokeResourceRead(t, ts, testRevokeResourceID, client.ResourceTypeURL)
	ts.addCustomer(http.MethodPut, "/v1/resources/"+testRevokeResourceID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("URL resource revoke must not touch tunnel sharing")
		w.WriteHeader(http.StatusInternalServerError)
	})
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+testRevokeResourceID, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		if body != "" {
			_, _ = w.Write([]byte(body))
		}
	})
	return newAdminTestHandler(t, ts)
}

func addRevokeResourceRead(t *testing.T, ts *adminTestServers, resourceID, resourceType string) {
	t.Helper()
	ts.addCustomer(http.MethodGet, "/v1/resources/"+resourceID, func(w http.ResponseWriter, _ *http.Request) {
		respondQURLEnvelope(t, w, clienttest.ResourceDetailData(resourceID, resourceType, testRevokeAlias))
	})
}

const (
	revokeNotFoundBody     = `{"error":{"title":"Not Found","detail":"resource gone","code":"not_found","status":404}}`
	revokeUnauthorizedBody = `{"error":{"title":"Unauthorized","detail":"bad key","code":"unauthorized","status":401}}`
)

// seedRevokeAlias seeds an admin workspace with testRevokeAlias bound to
// testRevokeResourceID in C_test.
func seedRevokeAlias(t *testing.T, ts *adminTestServers) {
	t.Helper()
	ts.seedAdmin(t)
	ts.seedPolicyAliasBindings(t, testAdminTeamID, "C_test", map[string]string{testRevokeAlias: testRevokeResourceID})
}

// revokeAliasBound reports whether testRevokeAlias is still bound in C_test.
func revokeAliasBound(t *testing.T, h *Handler) bool {
	t.Helper()
	_, found, err := h.cfg.AdminStore.LookupChannelAlias(context.Background(), testAdminTeamID, "C_test", testRevokeAlias)
	if err != nil {
		t.Fatalf("LookupChannelAlias: %v", err)
	}
	return found
}

// refuseRevokeDelete fails the test if DELETE /v1/resources/{resourceID} is reached.
func refuseRevokeDelete(t *testing.T, ts *adminTestServers, resourceID, why string) {
	t.Helper()
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+resourceID, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("DELETE issued " + why)
		w.WriteHeader(http.StatusNoContent)
	})
}

func TestRevokeResource_Success(t *testing.T) {
	h := newRevokeHandlerWithDeleteStatus(t, http.StatusNoContent, "")
	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if !strings.Contains(msg, "Revoked") || !strings.Contains(msg, testRevokeAlias) {
		t.Errorf("success message = %q, want revoke confirmation", msg)
	}
}

// TestRevokeResource_TunnelStopsSharingFirst fences the tunnel branch: the
// detail read must yield the tunnel type so sharing is turned off before DELETE.
func TestRevokeResource_TunnelStopsSharingFirst(t *testing.T) {
	ts := newAdminTestServers(t)
	addRevokeResourceRead(t, ts, testTunnelResourceID, client.ResourceTypeTunnel)
	var sharingOff, deletes atomic.Int32
	ts.addCustomer(http.MethodPut, "/v1/resources/"+testTunnelResourceID+"/sharing", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DesiredState string `json:"desired_state"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.DesiredState != "off" {
			t.Errorf("sharing update = %+v (err %v), want desired_state off", in, err)
		}
		sharingOff.Add(1)
		respondQURLEnvelope(t, w, map[string]any{
			"resource_id": testTunnelResourceID, "crid": testTunnelCRID,
			"desired_state": "off", "serving_epoch": 1, "connection_state": "stopped",
		})
	})
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+testTunnelResourceID, func(w http.ResponseWriter, _ *http.Request) {
		if sharingOff.Load() == 0 {
			t.Error("DELETE issued before sharing was turned off")
		}
		deletes.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)

	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testTunnelResourceID, testRevokeAlias)
	if !strings.Contains(msg, "Revoked") {
		t.Fatalf("tunnel revoke message = %q, want success", msg)
	}
	if sharingOff.Load() != 1 || deletes.Load() != 1 {
		t.Errorf("sharing off = %d, deletes = %d; want 1 each", sharingOff.Load(), deletes.Load())
	}
}

// TestRevokeResource_SuccessCarriesWorkloadNeutralTeardownNote fences the
// teardown story without assuming Docker: the reply must open with what revoke
// DID do (new viewers blocked, viewer sessions deleted) before naming the gap,
// condition Connector cleanup on one having been installed, and reserve the
// S3-origin instruction for the S3 static-site flow.
func TestRevokeResource_SuccessCarriesWorkloadNeutralTeardownNote(t *testing.T) {
	h := newRevokeHandlerWithDeleteStatus(t, http.StatusNoContent, "")
	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	for _, want := range []string{
		"New viewers are blocked",
		"viewer sessions deleted",
		"Workloads you run",
		"if you installed a qURL Connector for this resource",
		"S3 origin workload for an S3 static site",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("success message = %q, want workload-neutral teardown contract %q", msg, want)
		}
	}
}

// TestRevokeResource_FailureRepliesOmitTeardownNote fences the other half: on a
// failed revoke nothing was torn down upstream, so telling the admin to go
// delete containers would be wrong. The 404 branch is the sharp one — a typo'd
// id must not send someone hunting for a container this workspace never ran.
func TestRevokeResource_FailureRepliesOmitTeardownNote(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"not found", http.StatusNotFound, revokeNotFoundBody},
		{"auth rejected", http.StatusUnauthorized, revokeUnauthorizedBody},
		{"upstream 5xx", http.StatusInternalServerError, `{"error":{"title":"Internal","detail":"boom","code":"internal","status":500}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRevokeHandlerWithDeleteStatus(t, tc.status, tc.body)
			msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
			if strings.Contains(msg, revokeTeardownNote) {
				t.Errorf("status %d message = %q, want no teardown note on a failed revoke", tc.status, msg)
			}
		})
	}
}

// TestRevokeResource_NotFound fences the 404/410 surface: an already-revoked or
// stale id reads as a friendly "already revoked" hint, not a raw upstream error.
func TestRevokeResource_NotFound(t *testing.T) {
	h := newRevokeHandlerWithDeleteStatus(t, http.StatusNotFound, revokeNotFoundBody)
	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if !strings.Contains(msg, "not found") || !strings.Contains(msg, "already revoked") {
		t.Errorf("404 message = %q, want graceful already-revoked surface", msg)
	}
}

// TestRevokeResource_AuthRejected fences the 401/403 surface: a rejected API
// key points the admin at /qurl setup rather than a generic error.
func TestRevokeResource_AuthRejected(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		h := newRevokeHandlerWithDeleteStatus(t, status, revokeUnauthorizedBody)
		msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
		if !strings.Contains(msg, "API key was rejected") || !strings.Contains(msg, "setup") {
			t.Errorf("status %d message = %q, want setup guidance", status, msg)
		}
	}
}

// TestRevokeResource_Upstream5xx fences the generic upstream-error surface: a
// 5xx maps to a sanitized failure, not a leaked upstream body.
func TestRevokeResource_Upstream5xx(t *testing.T) {
	h := newRevokeHandlerWithDeleteStatus(t, http.StatusInternalServerError, `{"error":{"title":"Internal","detail":"boom","code":"internal","status":500}}`)
	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if !strings.Contains(msg, "Failed to revoke") {
		t.Errorf("5xx message = %q, want generic failure", msg)
	}
	if strings.Contains(msg, "boom") {
		t.Errorf("5xx message leaked upstream detail: %q", msg)
	}
}

// TestHandleRevoke_UsageOnBareRevoke fences the arg hint: bare `revoke` (no
// token) surfaces the usage hint synchronously rather than dispatching an
// unresolvable revoke or panicking.
func TestHandleRevoke_UsageOnBareRevoke(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.failOnAdminMutation(t, "bare revoke must not reach any mutation")
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	for _, text := range []string{"revoke", "revoke prod-db"} { // missing token, then missing sigil
		_, reply := inv.invokeAdmin(text, testAdminTeamID, testAdminUserID)
		if !strings.Contains(reply, "Usage") || !strings.Contains(reply, "revoke") {
			t.Errorf("%q: reply missing usage hint: %q", text, reply)
		}
	}
}

// TestHandleRevoke_AdminStoreUnconfigured fences the optional-AdminStore path
// for revoke: a deployment without slackdata wiring (AdminStore == nil) replies
// "Admin features are not configured" synchronously rather than panicking in
// the requireAdminSync nil-deref. Mirrors TestHandleAdmin_AdminStoreUnconfigured
// — revoke routes straight to handleRevoke, so it needs its own
// requireAdminStoreSync gate that the membership verbs get via handleAdmin.
func TestHandleRevoke_AdminStoreUnconfigured(t *testing.T) {
	t.Setenv("QURL_API_KEY", "test-key")
	h := newTestHandler(t, noopQURLServer(t))
	// newTestHandler builds without an AdminStore by default; the revoke
	// dispatch hits the requireAdminStoreSync nil-guard before requireAdminSync
	// can dereference the nil AdminStore.

	inv := newAdminSlashInvoker(t, h)
	// Sync path: the store guard fires before runAsync, so the reply is in the
	// synchronous body (not response_url) — same shape as the non-admin fence.
	_, reply := inv.invokeAdmin("revoke $"+testRevokeAlias, testAdminTeamID, testAdminUserID)
	if !strings.Contains(reply, "not configured") {
		t.Errorf("reply missing not-configured surface: %q", reply)
	}
}

// TestHandleRevoke_EmptyChannelRejected fences processRevoke's channel-required
// guard: resolveTokenForGet is channel-scoped, so a channel-less invocation
// can't authorize. Revoke must refuse with the channel-required copy and issue
// no DELETE (mirrors /qurl get and /qurl list's empty-channel guards).
func TestHandleRevoke_EmptyChannelRejected(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t) // admin gate must PASS so the refusal is the channel guard, not the admin gate
	ts.addCustomerPrefix(http.MethodDelete, "/v1/resources/", func(w http.ResponseWriter, _ *http.Request) {
		t.Errorf("DELETE reached for a channel-less revoke — must refuse before any resolve/delete")
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvokerOnChannel(t, h, "") // truly-empty channel_id

	_, _, async := inv.invokeAdminAsync("revoke $"+testRevokeAlias, testAdminTeamID, testAdminUserID)
	if !strings.Contains(async, channelRequiredMessage) {
		t.Errorf("empty channel_id should be refused with the channel-required copy: %q", async)
	}
}

// --- /qurl list Revoke button (block_actions) ---

// findActionButton returns the first button element across all `actions` blocks
// whose action_id matches, or nil. (createQurlButtonValues only inspects
// single-button `accessory` rows; the admin row's buttons live in an `actions`
// block.)
func findActionButton(blocks []any, actionID string) map[string]any {
	for _, b := range blocks {
		block, _ := b.(map[string]any)
		if block["type"] != "actions" {
			continue
		}
		els, _ := block["elements"].([]any)
		for _, e := range els {
			if el, _ := e.(map[string]any); el["action_id"] == actionID {
				return el
			}
		}
	}
	return nil
}

// withListEditWiring enables the full edit/revoke affordance wiring on h
// (OpenView + alias store), which listCallerCanEdit requires before the Edit
// and Revoke buttons render. Mirrors TestHandleListEditClick_OpensModal's setup.
func withListEditWiring(h *Handler) {
	h.SetAliasStore(h.cfg.AdminStore)
	h.cfg.OpenView = func(context.Context, string, string, []byte) error { return nil }
}

// TestHandleList_RendersRevokeButton fences that an admin `/qurl list` row
// carries a red Revoke button (style danger) guarded by a confirm dialog whose
// copy warns the action is irreversible and takes all the resource's qURLs.
func TestHandleList_RendersRevokeButton(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: testRevokeResourceID, testKeyType: client.ResourceTypeTunnel, testKeySlug: testRevokeAlias},
		}, "", false)
	})
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", testRevokeResourceID)
	h := newAdminTestHandler(t, ts)
	withListEditWiring(h)
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	blocks := parseSlackBlocks(t, inv.captured.waitForBody(t, 2*time.Second))

	btn := findActionButton(blocks, listRevokeTunnelActionID)
	if btn == nil {
		t.Fatalf("admin /qurl list row missing a Revoke button: %v", blocks)
	}
	if btn["style"] != blockKitStyleDanger {
		t.Errorf("Revoke button style = %v, want danger", btn["style"])
	}
	confirm, ok := btn["confirm"].(map[string]any)
	if !ok {
		t.Fatalf("Revoke button missing confirm dialog: %v", btn)
	}
	confirmText, _ := confirm["text"].(map[string]any)
	txt, _ := confirmText["text"].(string)
	if !strings.Contains(txt, "every qURL") || !strings.Contains(txt, "can't be undone") {
		t.Errorf("confirm dialog copy missing irreversible/all-qURLs warning: %v", confirm)
	}
	// Slack's confirm dialog doesn't render bold, so a `*…*` span would show its
	// raw asterisks (the popup looked unformatted). Pin that the copy stays free
	// of bold markers — a regression re-introducing them fails here.
	if strings.Contains(txt, "*") {
		t.Errorf("confirm dialog copy carries mrkdwn bold markers; they render as raw asterisks in Slack's confirm dialog: %q", txt)
	}
	// The button value must carry the resolved resource_id so the click
	// handler revokes without a slug re-resolve.
	if v, _ := btn["value"].(string); !strings.Contains(v, testRevokeResourceID) {
		t.Errorf("Revoke button value missing resource_id: %q", v)
	}
}

// TestHandleList_NoRevokeButtonForNonAdmin fences the render gate: even with
// the full edit/revoke wiring present, a NON-admin's /qurl list shows neither
// the Revoke nor the Edit button — both gate on listCallerCanEdit → the bot's
// CheckAdmin (owner or admin_slack_user_ids), not the Slack workspace-admin
// role. The Create qURL button still renders; the list itself works for all.
func TestHandleList_NoRevokeButtonForNonAdmin(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedNonAdmin(t) // workspace bound, but testAdminUserID is NOT on the admin set
	ts.addCustomer("GET", "/v1/resources", func(w http.ResponseWriter, _ *http.Request) {
		writeResourceListFixture(t, w, []map[string]any{
			{testKeyResourceID: testRevokeResourceID, testKeyType: client.ResourceTypeTunnel, testKeySlug: testRevokeAlias},
		}, "", false)
	})
	ts.seedChannelExposure(t, testAdminTeamID, "C_test", testRevokeResourceID)
	h := newAdminTestHandler(t, ts)
	withListEditWiring(h) // wiring is present — the gate is the caller's bot-admin status, not the wiring
	inv := newAdminSlashInvoker(t, h)

	if status, _ := inv.invokeAdmin("list", testAdminTeamID, testAdminUserID); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	blocks := parseSlackBlocks(t, inv.captured.waitForBody(t, 2*time.Second))
	if btn := findActionButton(blocks, listRevokeTunnelActionID); btn != nil {
		t.Errorf("non-admin /qurl list rendered a Revoke button: %v", btn)
	}
	if btn := findActionButton(blocks, listEditTunnelActionID); btn != nil {
		t.Errorf("non-admin /qurl list rendered an Edit button: %v", btn)
	}
	if len(createQurlButtonValues(t, blocks)) == 0 {
		t.Errorf("non-admin /qurl list rendered no Create qURL button (list should still work): %v", blocks)
	}
}

// TestHandleListRevokeClick_Revokes fences the happy path: an admin clicking
// Revoke (after the confirm) acks 200 and revokes the row's resource via
// DELETE /v1/resources/{id}, posting the confirmation to response_url.
func TestHandleListRevokeClick_Revokes(t *testing.T) {
	// This test changes the default logger and must remain sequential.
	var logs bytes.Buffer
	previousLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLog) })
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	addRevokeResourceRead(t, ts, testRevokeResourceID, client.ResourceTypeURL)
	var hits atomic.Int32
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+testRevokeResourceID, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	val, ok := buildTunnelRevokeButtonValue(testRevokeResourceID, testRevokeAlias)
	if !ok {
		t.Fatal("buildTunnelRevokeButtonValue ok=false for a normal row")
	}
	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, listRevokeTunnelActionID, val)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("revoke click ack = %d %q, want 200 {}", w.Code, w.Body.String())
	}

	async := parseSlackText(t, inv.captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(async, "Revoked") || !strings.Contains(async, testRevokeAlias) {
		t.Errorf("async reply missing revoke confirmation: %q", async)
	}
	h.Wait()
	for _, key := range []string{"team_id", "user_id", "resource_id"} {
		if !bytes.Contains(logs.Bytes(), []byte(`"`+key+`":`)) {
			t.Fatalf("missing click identity field %s", key)
		}
	}
	if logs.Len() == 0 {
		t.Fatal("revoke click emitted no log records")
	}
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		for _, key := range []string{"team_id", "user_id", "resource_id"} {
			if bytes.Count(line, []byte(`"`+key+`":`)) > 1 {
				t.Fatalf("duplicate click log field %s", key)
			}
		}
	}
	if hits.Load() != 1 {
		t.Errorf("DELETE fired %d times, want 1", hits.Load())
	}
}

// TestHandleListRevokeClick_NonAdminDenied fences the mutation re-gate: a
// non-admin click (the button shouldn't render for them, but the handler
// re-checks anyway) is denied and issues no DELETE.
func TestHandleListRevokeClick_NonAdminDenied(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedNonAdmin(t)
	var hits atomic.Int32
	ts.addCustomerPrefix(http.MethodDelete, "/v1/resources/", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	val, _ := buildTunnelRevokeButtonValue(testRevokeResourceID, testRevokeAlias)
	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, listRevokeTunnelActionID, val)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	async := parseSlackText(t, inv.captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(async, "admin-only") {
		t.Errorf("non-admin revoke click should be denied: %q", async)
	}
	if hits.Load() != 0 {
		t.Errorf("DELETE fired despite non-admin re-gate (hits = %d)", hits.Load())
	}
}

// TestHandleListRevokeClick_UnparseableValue fences that a malformed button
// value posts the failure notice and never issues a DELETE.
func TestHandleListRevokeClick_UnparseableValue(t *testing.T) {
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	var hits atomic.Int32
	ts.addCustomerPrefix(http.MethodDelete, "/v1/resources/", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)
	inv := newAdminSlashInvoker(t, h)

	body := listCreateQurlBlockActionsBody(t, testAdminTeamID, testAdminUserID, "C_test", inv.responseU.URL, listRevokeTunnelActionID, "not json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	async := parseSlackText(t, inv.captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(async, commonRevokeFailedMessage) {
		t.Errorf("unparseable revoke value should post the failure notice: %q", async)
	}
	if hits.Load() != 0 {
		t.Errorf("DELETE fired for an unparseable value (hits = %d)", hits.Load())
	}
}

// TestRevokeResource_PurgesChannelBindings reproduces the orphaned-`$alias` bug
// and fences its fix: revoking a resource must sweep it out of EVERY channel
// policy in the team — both the alias_bindings entries pointing at it and the
// allowed_resource_ids membership — so it can't leave a ghost alias that still
// reports "already bound" while /qurl list shows nothing. Unrelated bindings in
// the same channel must survive, and the sweep must reach channels other than the
// one the revoke was issued from.
func TestRevokeResource_PurgesChannelBindings(t *testing.T) {
	const (
		survivorResourceID = "r_survivor1"
		otherChannelID     = "C_other1"
		keepAlias          = "keepme"
	)
	ts := newAdminTestServers(t)
	ts.seedAdmin(t)
	// C_test binds two aliases: testRevokeAlias → the resource we revoke, and
	// keepAlias → an unrelated survivor that must remain bound afterwards.
	ts.seedPolicyAliasBindings(t, testAdminTeamID, "C_test", map[string]string{
		testRevokeAlias: testRevokeResourceID,
		keepAlias:       survivorResourceID,
	})
	// A SECOND channel exposes the revoked resource via allowed_resource_ids only
	// (no alias) — proves the sweep is team-wide and clears the SS surface too.
	ts.seedChannelExposure(t, testAdminTeamID, otherChannelID, testRevokeResourceID)
	addRevokeResourceRead(t, ts, testRevokeResourceID, client.ResourceTypeURL)
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+testRevokeResourceID, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)

	msg := h.revokeResource(testPolicyContext(context.Background(), t, h.cfg.AdminStore, testAdminTeamID, testAdminUserID), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if !strings.Contains(msg, "Revoked") {
		t.Fatalf("revoke message = %q, want a success confirmation", msg)
	}

	store := h.cfg.AdminStore
	ctx := context.Background()

	// The revoked resource's alias is gone from C_test (the orphan is purged)...
	if _, found, err := store.LookupChannelAlias(ctx, testAdminTeamID, "C_test", testRevokeAlias); err != nil || found {
		t.Errorf("alias %q still bound in C_test after revoke (found=%v, err=%v) — orphaned binding not purged", testRevokeAlias, found, err)
	}
	// ...but the unrelated alias is untouched.
	if rid, found, err := store.LookupChannelAlias(ctx, testAdminTeamID, "C_test", keepAlias); err != nil || !found || rid != survivorResourceID {
		t.Errorf("unrelated alias %q was wrongly removed (rid=%q, found=%v, err=%v)", keepAlias, rid, found, err)
	}
	// C_test's allow-set no longer carries the revoked id, but still carries the survivor.
	cTest, err := store.ChannelScopedResourceIDs(ctx, testAdminTeamID, "C_test")
	if err != nil {
		t.Fatalf("allow-set read (C_test): %v", err)
	}
	if _, ok := cTest[testRevokeResourceID]; ok {
		t.Errorf("revoked id still in C_test allow-set: %v", cTest)
	}
	if _, ok := cTest[survivorResourceID]; !ok {
		t.Errorf("survivor id missing from C_test allow-set: %v", cTest)
	}
	// The team-wide sweep reached the other channel and cleared its SS membership.
	cOther, err := store.ChannelScopedResourceIDs(ctx, testAdminTeamID, otherChannelID)
	if err != nil {
		t.Fatalf("allow-set read (%s): %v", otherChannelID, err)
	}
	if _, ok := cOther[testRevokeResourceID]; ok {
		t.Errorf("revoked id still in %s allow-set — team-wide sweep missed it: %v", otherChannelID, cOther)
	}
}

// TestRevokeResource_PurgesOnReadGone fences the read-404 branch: when the
// pre-delete GET already reports the resource gone, the orphaned alias is swept
// and no DELETE is issued.
func TestRevokeResource_PurgesOnReadGone(t *testing.T) {
	ts := newAdminTestServers(t)
	seedRevokeAlias(t, ts)
	ts.addCustomer(http.MethodGet, "/v1/resources/"+testRevokeResourceID, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(revokeNotFoundBody))
	})
	refuseRevokeDelete(t, ts, testRevokeResourceID, "after the read reported the resource gone")
	h := newAdminTestHandler(t, ts)

	msg := h.revokeResource(testPolicyContext(context.Background(), t, h.cfg.AdminStore, testAdminTeamID, testAdminUserID), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if !strings.Contains(msg, "not found") {
		t.Fatalf("revoke message = %q, want the already-revoked surface", msg)
	}
	if revokeAliasBound(t, h) {
		t.Errorf("alias %q still bound after the read reported the resource gone", testRevokeAlias)
	}
}

// TestRevokeResource_ReadAuthRejected fences the read-side 401/403 arm: setup
// guidance, no DELETE, and bindings kept (auth failure proves nothing is gone).
func TestRevokeResource_ReadAuthRejected(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ts := newAdminTestServers(t)
			seedRevokeAlias(t, ts)
			ts.addCustomer(http.MethodGet, "/v1/resources/"+testRevokeResourceID, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(revokeUnauthorizedBody))
			})
			ts.addCustomer(http.MethodPut, "/v1/resources/"+testRevokeResourceID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
				t.Error("sharing attempted after read auth rejection")
				w.WriteHeader(http.StatusForbidden)
			})
			refuseRevokeDelete(t, ts, testRevokeResourceID, "after the read was auth-rejected")
			h := newAdminTestHandler(t, ts)
			result := h.revokeResourceResult(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
			if result.audit.success || !strings.Contains(result.cardText, "API key was rejected") {
				t.Errorf("read auth rejection result = %+v, want failure and setup guidance", result)
			}
			if !revokeAliasBound(t, h) {
				t.Error("alias purged after auth-rejected read")
			}
		})
	}
}

const testRevokeUnknownType = "future_type"

// Typed rows use a valid detail envelope (readStatus is unused); otherwise it selects the
// malformed/error response, with zero simulating a lost connection.
// Inspection is advisory for an authorized revoke; DELETE decides success.
func TestRevokeResource_InspectionFallback(t *testing.T) {
	for _, tc := range []struct {
		name, resourceType                      string
		readStatus, sharingStatus, deleteStatus int
	}{
		{"future type", testRevokeUnknownType, 200, 200, 204},
		{"transit type", "transit", 200, 200, 204},
		{"malformed read", "", 200, 200, 204},
		{"read unavailable", "", 500, 200, 204},
		{"read and sharing unavailable", "", 500, 500, 204},
		{"read unavailable then delete not found", "", 500, 200, 404},
		{"read unavailable then delete gone", "", 500, 200, 410},
		{"read rate limited", "", 429, 200, 204},
		{"read transport failure", "", 0, 200, 204},
		{"best effort sharing failure", testRevokeUnknownType, 200, 500, 204},
		{"unknown type has no sharing endpoint", "transit", 200, 404, 204},
		{"optional sharing unauthorized", testRevokeUnknownType, 200, 401, 204},
		{"optional sharing forbidden", "transit", 200, 403, 204},
		{"delete failed", testRevokeUnknownType, 200, 200, 500},
		{"delete unauthorized", testRevokeUnknownType, 200, 200, 401},
		{"delete forbidden", testRevokeUnknownType, 200, 200, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newAdminTestServers(t)
			ts.seedAdmin(t)
			ts.seedPolicyAliasBindings(t, testAdminTeamID, "C_test", map[string]string{testRevokeAlias: testTunnelResourceID})
			if tc.resourceType != "" {
				addRevokeResourceRead(t, ts, testTunnelResourceID, tc.resourceType)
			} else {
				ts.addCustomer(http.MethodGet, "/v1/resources/"+testTunnelResourceID, func(w http.ResponseWriter, _ *http.Request) {
					if tc.readStatus == 0 {
						hj, ok := w.(http.Hijacker)
						if !ok {
							t.Error("test server does not support connection hijacking")
							return
						}
						conn, _, err := hj.Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
						return
					}
					if tc.readStatus == http.StatusOK {
						respondQURLEnvelope(t, w, map[string]any{"qurls": []any{}})
						return
					}
					w.WriteHeader(tc.readStatus)
					_, _ = w.Write([]byte(`{"error":{"title":"Upstream","detail":"private-upstream-detail"}}`))
				})
			}
			var sharing, deletes atomic.Int32
			ts.addCustomer(http.MethodPut, "/v1/resources/"+testTunnelResourceID+"/sharing", func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					DesiredState string `json:"desired_state"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.DesiredState != "off" {
					t.Errorf("sharing request = %+v (%v), want off", in, err)
				}
				sharing.Add(1)
				if tc.sharingStatus != 200 {
					w.WriteHeader(tc.sharingStatus)
					return
				}
				respondQURLEnvelope(t, w, map[string]any{
					"resource_id": testTunnelResourceID, "crid": testTunnelCRID,
					"desired_state": "off", "serving_epoch": 1, "connection_state": "stopped",
				})
			})
			ts.addCustomer(http.MethodDelete, "/v1/resources/"+testTunnelResourceID, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("DELETE omitted workspace authentication")
				}
				if sharing.Load() == 0 {
					t.Error("DELETE preceded the best-effort sharing stop")
				}
				deletes.Add(1)
				w.WriteHeader(tc.deleteStatus)
				if tc.deleteStatus == 500 {
					_, _ = w.Write([]byte(`{"error":{"title":"Upstream","detail":"private-upstream-detail"}}`))
				}
			})
			h := newAdminTestHandler(t, ts)
			result := h.revokeResourceResult(testPolicyContext(context.Background(), t, h.cfg.AdminStore, testAdminTeamID, testAdminUserID), slog.Default(), testAdminTeamID, testAdminUserID, testTunnelResourceID, testRevokeAlias)
			if sharing.Load() == 0 || deletes.Load() == 0 {
				t.Errorf("sharing calls=%d, deletes=%d; want both", sharing.Load(), deletes.Load())
			}
			wantSuccess := tc.deleteStatus == http.StatusNoContent
			if result.audit.success != wantSuccess {
				t.Errorf("audit success=%v, want %v", result.audit.success, wantSuccess)
			}
			if wantSuccess && (!strings.Contains(result.cardText, "Revoked") || !strings.Contains(result.cardText, "Lifecycle checks were incomplete") || !strings.Contains(result.audit.display, "Lifecycle checks were incomplete")) {
				t.Errorf("missing degraded success: card=%q, audit=%q", result.cardText, result.audit.display)
			}
			if strings.Contains(result.cardText, "private-upstream-detail") || strings.Contains(result.cardText, "data.resource") {
				t.Errorf("reply leaked upstream detail: %q", result.cardText)
			}
			gone := tc.deleteStatus == http.StatusNotFound || tc.deleteStatus == http.StatusGone
			if gone && (!strings.Contains(result.cardText, "not found") || strings.Contains(result.cardText, "Lifecycle checks")) {
				t.Errorf("gone resource reply = %q, want not-found without lifecycle note", result.cardText)
			}
			if bound := revokeAliasBound(t, h); bound != (!wantSuccess && !gone) {
				t.Errorf("alias bound=%v after success=%v, gone=%v", bound, wantSuccess, gone)
			}
		})
	}
}

// TestRevokeResource_TunnelSharingGoneStillDeletes fences the concurrent-delete
// tolerance: a 404 from the sharing stop still proceeds into the DELETE.
func TestRevokeResource_TunnelSharingGoneStillDeletes(t *testing.T) {
	ts := newAdminTestServers(t)
	addRevokeResourceRead(t, ts, testTunnelResourceID, client.ResourceTypeTunnel)
	ts.addCustomer(http.MethodPut, "/v1/resources/"+testTunnelResourceID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(revokeNotFoundBody))
	})
	var deletes atomic.Int32
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+testTunnelResourceID, func(w http.ResponseWriter, _ *http.Request) {
		deletes.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	h := newAdminTestHandler(t, ts)

	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testTunnelResourceID, testRevokeAlias)
	if !strings.Contains(msg, "Revoked") || deletes.Load() != 1 {
		t.Errorf("message = %q, deletes = %d; want Revoked after one DELETE", msg, deletes.Load())
	}
}

// TestRevokeResource_TunnelSharingFailureRefusesDelete fences the abort arm: a
// non-404 sharing-stop failure must not delete a resource that may still serve.
func TestRevokeResource_TunnelSharingFailureRefusesDelete(t *testing.T) {
	ts := newAdminTestServers(t)
	addRevokeResourceRead(t, ts, testTunnelResourceID, client.ResourceTypeTunnel)
	ts.addCustomer(http.MethodPut, "/v1/resources/"+testTunnelResourceID+"/sharing", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"title":"Internal","detail":"boom","code":"internal","status":500}}`))
	})
	refuseRevokeDelete(t, ts, testTunnelResourceID, "after sharing failed to stop")
	h := newAdminTestHandler(t, ts)

	msg := h.revokeResource(context.Background(), slog.Default(), testAdminTeamID, testAdminUserID, testTunnelResourceID, testRevokeAlias)
	if !strings.Contains(msg, "Failed to stop sharing") {
		t.Errorf("sharing failure message = %q, want the stop-sharing failure", msg)
	}
}

// TestRevokeResource_PurgesOnAlreadyGone fences the out-of-band-delete case: when
// the upstream DELETE returns 404/Gone (the resource was already removed by some
// other surface — API/SDK/MCP/CLI/expiry — without sweeping the bot's policies),
// the orphaned `$alias` is MOST likely to exist. The cascade must still run on
// that path, not only on the live-delete path.
func TestRevokeResource_PurgesOnAlreadyGone(t *testing.T) {
	ts := newAdminTestServers(t)
	seedRevokeAlias(t, ts)
	// The read must succeed so the 404 comes from DELETE, the branch under test.
	addRevokeResourceRead(t, ts, testRevokeResourceID, client.ResourceTypeURL)
	ts.addCustomer(http.MethodDelete, "/v1/resources/"+testRevokeResourceID, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(revokeNotFoundBody))
	})
	h := newAdminTestHandler(t, ts)

	msg := h.revokeResource(testPolicyContext(context.Background(), t, h.cfg.AdminStore, testAdminTeamID, testAdminUserID), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if !strings.Contains(msg, "not found") {
		t.Fatalf("revoke message = %q, want the already-revoked surface", msg)
	}
	if _, found, err := h.cfg.AdminStore.LookupChannelAlias(context.Background(), testAdminTeamID, "C_test", testRevokeAlias); err != nil || found {
		t.Errorf("alias %q still bound after revoking an already-gone resource (found=%v, err=%v) — the orphan must be swept on the 404 path too", testRevokeAlias, found, err)
	}
}

// TestRevokeResource_AdvisoryTimeoutsReserveDeleteBudget checks the request
// contexts without sleeping through real timeouts on every CI run.
func TestRevokeResource_AdvisoryTimeoutsReserveDeleteBudget(t *testing.T) {
	ts := newAdminTestServers(t)
	seedRevokeAlias(t, ts)
	h := newAdminTestHandler(t, ts)
	ctx, cancel := context.WithTimeout(t.Context(), asyncWorkTimeout)
	defer cancel()
	workerDeadline, _ := ctx.Deadline()
	var probes, deletes int
	h.cfg.NewClient = func(key string) *client.Client {
		return client.New(ts.customerServer.URL, key, client.WithRetry(0), client.WithHTTPClient(&http.Client{
			Transport: testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				deadline, ok := req.Context().Deadline()
				if req.Method == http.MethodDelete {
					deletes++
					if !ok || !deadline.Equal(workerDeadline) || req.Context().Err() != nil {
						t.Error("DELETE did not retain the live worker context")
					}
					return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Header: make(http.Header)}, nil
				}
				probes++
				if !ok || time.Until(deadline) > asyncWorkTimeout/4 {
					t.Error("advisory request can consume the authoritative DELETE budget")
				}
				return nil, context.DeadlineExceeded
			}),
		}))
	}
	result := h.revokeResourceResult(testPolicyContext(ctx, t, h.cfg.AdminStore, testAdminTeamID, testAdminUserID), slog.Default(), testAdminTeamID, testAdminUserID, testRevokeResourceID, testRevokeAlias)
	if probes != 2 || deletes != 1 || !result.audit.success || revokeAliasBound(t, h) {
		t.Errorf("probes=%d, deletes=%d, success=%v; want two bounded failures followed by confirmed revoke and cleanup", probes, deletes, result.audit.success)
	}
}

func TestRevokeResourceEscapesUntrustedLogFields(t *testing.T) {
	for name, tc := range map[string]struct {
		readFails    bool
		deleteStatus int
	}{
		"read failure":              {true, http.StatusInternalServerError},
		"unknown type":              {false, http.StatusInternalServerError},
		"read failure with cleanup": {true, http.StatusNoContent},
		"unknown type with cleanup": {false, http.StatusNoContent},
	} {
		t.Run(name, func(t *testing.T) {
			ts := newAdminTestServers(t)
			const resourceID = "r_probe\r\nforged"
			path := "/v1/resources/" + resourceID
			upstreamFailure := func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"title": "upstream\r\nforged", "status": 500}})
			}
			ts.addCustomer(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
				if tc.readFails {
					upstreamFailure(w, r)
					return
				}
				respondQURLEnvelope(t, w, map[string]any{"resource": map[string]any{"resource_id": resourceID, "type": "future\r\nforged"}})
			})
			ts.addCustomer(http.MethodPut, path+"/sharing", upstreamFailure)
			var deletes atomic.Int32
			ts.addCustomer(http.MethodDelete, path, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != path {
					t.Error("log escaping changed the resource identity")
				}
				deletes.Add(1)
				if tc.deleteStatus == http.StatusNoContent {
					w.WriteHeader(tc.deleteStatus)
					return
				}
				upstreamFailure(w, r)
			})
			h := newAdminTestHandler(t, ts)
			ts.ddb.SetQueryErr(ts.tableNames.channelPolicy, errors.New("sweep\r\nforged"))
			var logs bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&logs, nil)).With(
				"team_id", sanitizeLogValue("T_probe\r\nforged"),
				"user_id", sanitizeLogValue("U_probe\r\nforged"),
			)
			result := h.revokeResourceResult(t.Context(), log, "T_probe\r\nforged", "U_probe\r\nforged", resourceID, testRevokeAlias)
			if result.audit.success != (tc.deleteStatus == http.StatusNoContent) || deletes.Load() != 1 {
				t.Fatalf("success=%v, DELETE calls=%d", result.audit.success, deletes.Load())
			}
			for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
				for _, key := range []string{"team_id", "user_id", "resource_id"} {
					if bytes.Count(line, []byte(`"`+key+`":`)) > 1 {
						t.Fatalf("duplicate log field %s", key)
					}
				}
			}
			decoder := json.NewDecoder(&logs)
			entries := 0
			sawSweep := false
			for {
				var entry map[string]any
				if err := decoder.Decode(&entry); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				entries++
				if entry["msg"] == "revoke: channel-binding sweep failed; an orphaned alias may remain" {
					sawSweep = true
				}
				for key, value := range entry {
					if text, ok := value.(string); ok && strings.ContainsAny(text, "\r\n") {
						t.Fatalf("log field %s contains raw control bytes: %q", key, text)
					}
				}
			}
			if tc.deleteStatus == http.StatusNoContent && !sawSweep {
				t.Fatal("successful revoke did not exercise binding cleanup")
			}
			if entries < 3 {
				t.Fatalf("log entries=%d, want read/type, sharing, and DELETE failures", entries)
			}
		})
	}
}
