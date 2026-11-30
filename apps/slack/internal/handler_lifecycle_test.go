package internal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/layervai/qurl-integrations/apps/slack/internal/slackdata"
	"github.com/layervai/qurl-integrations/shared/auth"
)

// recordingStateDeleter is a recordingAuthProvider that also satisfies
// workspaceStateDeleter, so purgeWorkspace's capability type-assertion succeeds
// and the workspace_state delete is exercised. The bare recordingAuthProvider
// (used by the uninstall tests) deliberately does NOT implement it, which keeps
// those tests asserting the "provider can't delete a row" skip path.
type recordingStateDeleter struct {
	recordingAuthProvider
	deleteStateCalls        int
	deleteStateWorkspaceID  string
	deleteStateWorkspaceIDs []string
	deleteStateCutoff       time.Time
	deleteStateCutoffs      []time.Time
	deleteStateErr          error
}

func (p *recordingStateDeleter) DeleteWorkspaceState(_ context.Context, workspaceID string) error {
	p.deleteStateCalls++
	p.deleteStateWorkspaceID = workspaceID
	p.deleteStateWorkspaceIDs = append(p.deleteStateWorkspaceIDs, workspaceID)
	return p.deleteStateErr
}

func (p *recordingStateDeleter) DeleteWorkspaceStateBeforeWithIdentity(_ context.Context, workspaceID string, cutoff time.Time) (auth.DeletedWorkspaceStateIdentity, error) {
	p.deleteStateCalls++
	p.deleteStateWorkspaceID = workspaceID
	p.deleteStateWorkspaceIDs = append(p.deleteStateWorkspaceIDs, workspaceID)
	p.deleteStateCutoff = cutoff
	p.deleteStateCutoffs = append(p.deleteStateCutoffs, cutoff)
	if p.deleteStateErr != nil {
		return auth.DeletedWorkspaceStateIdentity{}, p.deleteStateErr
	}
	return auth.DeletedWorkspaceStateIdentity{Deleted: true}, nil
}

// appUninstalledBody is a signature-valid Events API app_uninstalled envelope for
// the given team. tokens_revoked carries an inner tokens object; app_uninstalled
// carries just the inner type.
func appUninstalledBody(teamID string) string {
	return `{"type":"event_callback","team_id":"` + teamID + `","api_app_id":"A1","event_id":"EvUninstall","event":{"type":"app_uninstalled"}}`
}

func appUninstalledEnterpriseBody(enterpriseID string) string {
	return `{"type":"event_callback","enterprise_id":"` + enterpriseID + `","api_app_id":"A1","event_id":"EvEnterpriseUninstall","event":{"type":"app_uninstalled"}}`
}

func appUninstalledGridBody(teamID, enterpriseID string) string {
	return `{"type":"event_callback","team_id":"` + teamID + `","enterprise_id":"` + enterpriseID + `","api_app_id":"A1","event_id":"EvGridUninstall",` +
		`"authorizations":[{"enterprise_id":"` + enterpriseID + `","team_id":"` + teamID + `","is_enterprise_install":true}],` +
		`"event":{"type":"app_uninstalled"}}`
}

func appUninstalledGridTeamBody(teamID, enterpriseID string) string {
	return `{"type":"event_callback","team_id":"` + teamID + `","enterprise_id":"` + enterpriseID + `","api_app_id":"A1","event_id":"EvGridTeamUninstall",` +
		`"authorizations":[{"enterprise_id":"` + enterpriseID + `","team_id":"` + teamID + `","is_enterprise_install":false}],` +
		`"event":{"type":"app_uninstalled"}}`
}

func tokensRevokedBody(teamID string) string {
	return `{"type":"event_callback","team_id":"` + teamID + `","api_app_id":"A1","event_id":"EvRevoke",` +
		`"event":{"type":"tokens_revoked","tokens":{"bot":["B123"]}}}`
}

func userTokensRevokedBody(teamID string) string {
	return `{"type":"event_callback","team_id":"` + teamID + `","api_app_id":"A1","event_id":"EvUserRevoke",` +
		`"event":{"type":"tokens_revoked","tokens":{"oauth":["U123"]}}}`
}

// newLifecycleTestHandler wires an admin handler (real *slackdata.Store over
// fakeDDB) with a state-deleting provider, and seeds a fully-populated workspace:
// a workspace_mappings admin row plus two channel_policies rows. Returns the
// handler, the provider (for delete-call assertions), and the test servers (for
// store-read assertions).
func newLifecycleTestHandler(t *testing.T) (*Handler, *recordingStateDeleter, *adminTestServers) {
	t.Helper()
	return newLifecycleTestHandlerForWorkspace(t, testAdminTeamID)
}

func newLifecycleTestHandlerForWorkspace(t *testing.T, workspaceID string) (*Handler, *recordingStateDeleter, *adminTestServers) {
	t.Helper()
	ts := newAdminTestServers(t)
	ts.seedWorkspace(t, workspaceID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)
	ts.seedPolicyAliasBindings(t, workspaceID, "C_one", map[string]string{"grafana": "r_aaa"})
	ts.seedPolicySet(t, workspaceID, "C_two", "", []string{"r_bbb"})
	provider := &recordingStateDeleter{recordingAuthProvider: recordingAuthProvider{apiKey: "test-key"}}
	h := newAdminTestHandler(t, ts)
	h.cfg.AuthProvider = provider
	h.cfg.AgentStore = &slackdata.AgentStore{Client: newMemAgentDDB(), TableName: "agent_state"}
	seedLifecycleAgentState(t, h.cfg.AgentStore, workspaceID)
	attachLifecycleTestQueue(h)
	return h, provider, ts
}

func seedLifecycleAgentState(t *testing.T, store *slackdata.AgentStore, partition string) {
	t.Helper()
	if err := store.PutPendingAction(context.Background(), partition, "pending_agent", []byte(`{"action":"get"}`)); err != nil {
		t.Fatalf("seed agent pending action: %v", err)
	}
}

func assertLifecycleAgentStatePurged(t *testing.T, store *slackdata.AgentStore, partition string) {
	t.Helper()
	if payload, found, err := store.LoadPendingAction(context.Background(), partition, "pending_agent"); err != nil || found || payload != nil {
		t.Fatalf("LoadPendingAction after purge: payload=%q found=%v err=%v, want absent", payload, found, err)
	}
}

func assertLifecycleAgentStatePresent(t *testing.T, store *slackdata.AgentStore, partition string) {
	t.Helper()
	if payload, found, err := store.LoadPendingAction(context.Background(), partition, "pending_agent"); err != nil || !found || payload == nil {
		t.Fatalf("agent metadata for partition %q was unexpectedly purged: payload=%q found=%v err=%v", partition, payload, found, err)
	}
}

func TestHandleLifecycleEvent_AppUninstalledPurgesWorkspace(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	_ = ts // seeded rows are read back through h.cfg.AdminStore below

	w := httptest.NewRecorder()
	body := appUninstalledBody(testAdminTeamID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))

	// Slack must get a prompt 200 regardless of the purge outcome.
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	// The purge runs on a tracked async goroutine; drain it before asserting.
	h.Wait()

	// workspace_state delete attempted with the right workspace id.
	if provider.deleteStateCalls != 1 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 1", provider.deleteStateCalls)
	}
	if provider.deleteStateWorkspaceID != testAdminTeamID {
		t.Fatalf("DeleteWorkspaceState workspaceID = %q, want %q", provider.deleteStateWorkspaceID, testAdminTeamID)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)

	// workspace_mappings row gone: ListAdmins now 404s.
	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins after purge: err = %v, want 404 *Error (mapping row should be gone)", err)
	}

	// channel_policies rows gone: both seeded channels read empty.
	for _, ch := range []string{"C_one", "C_two"} {
		entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, ch)
		if err != nil {
			t.Fatalf("GetChannelPolicy(%q) after purge: %v", ch, err)
		}
		if len(entries) != 0 {
			t.Fatalf("GetChannelPolicy(%q) after purge = %v, want empty (policy row should be gone)", ch, entries)
		}
	}
}

func TestHandleLifecycleEvent_EnterpriseFallbackPurgesWorkspace(t *testing.T) {
	h, provider, ts := newLifecycleTestHandlerForWorkspace(t, testEnterpriseID)
	_ = ts

	w := httptest.NewRecorder()
	body := appUninstalledEnterpriseBody(testEnterpriseID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	if provider.deleteStateCalls != 1 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 1", provider.deleteStateCalls)
	}
	if provider.deleteStateWorkspaceID != testEnterpriseID {
		t.Fatalf("DeleteWorkspaceState workspaceID = %q, want %q", provider.deleteStateWorkspaceID, testEnterpriseID)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testEnterpriseID)

	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testEnterpriseID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins after enterprise purge: err = %v, want 404 *Error", err)
	}
	for _, ch := range []string{"C_one", "C_two"} {
		entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testEnterpriseID, ch)
		if err != nil {
			t.Fatalf("GetChannelPolicy(%q) after enterprise purge: %v", ch, err)
		}
		if len(entries) != 0 {
			t.Fatalf("GetChannelPolicy(%q) after enterprise purge = %v, want empty", ch, entries)
		}
	}
}

func TestHandleLifecycleEvent_EnterpriseGridOrgInstallPurgesEnterpriseAndTeamAgentState(t *testing.T) {
	h, provider, ts := newLifecycleTestHandlerForWorkspace(t, testEnterpriseID)
	ts.seedWorkspace(t, testAdminTeamID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)
	ts.seedPolicyAliasBindings(t, testAdminTeamID, "C_team", map[string]string{"grafana": "r_team"})
	seedLifecycleAgentState(t, h.cfg.AgentStore, testAdminTeamID)

	w := httptest.NewRecorder()
	body := appUninstalledGridBody(testAdminTeamID, testEnterpriseID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	wantIDs := testEnterpriseID
	if got := strings.Join(provider.deleteStateWorkspaceIDs, ","); got != wantIDs {
		t.Fatalf("DeleteWorkspaceState ids = %q, want %q", got, wantIDs)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testEnterpriseID)
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)

	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testEnterpriseID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins(%q) after Grid purge: err = %v, want 404 *Error", testEnterpriseID, err)
	}
	if _, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID); err != nil {
		t.Fatalf("ListAdmins(%q) after agent-state-only team sweep: %v", testAdminTeamID, err)
	}
	for _, ch := range []string{"C_one", "C_two"} {
		entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testEnterpriseID, ch)
		if err != nil {
			t.Fatalf("GetChannelPolicy(%q) after Grid purge: %v", ch, err)
		}
		if len(entries) != 0 {
			t.Fatalf("GetChannelPolicy(%q) after Grid purge = %v, want empty", ch, entries)
		}
	}
	teamEntries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, "C_team")
	if err != nil {
		t.Fatalf("GetChannelPolicy(team) after agent-state-only team sweep: %v", err)
	}
	if len(teamEntries) == 0 {
		t.Fatalf("GetChannelPolicy(team) after agent-state-only team sweep = empty, want preserved mixed-install policy")
	}
}

func TestHandleLifecycleEvent_EnterpriseGridTeamInstallPurgesTeamKeyOnly(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	ts.seedWorkspace(t, testEnterpriseID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)
	seedLifecycleAgentState(t, h.cfg.AgentStore, testEnterpriseID)

	w := httptest.NewRecorder()
	body := appUninstalledGridTeamBody(testAdminTeamID, testEnterpriseID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	wantIDs := testAdminTeamID
	if got := strings.Join(provider.deleteStateWorkspaceIDs, ","); got != wantIDs {
		t.Fatalf("DeleteWorkspaceState ids = %q, want %q", got, wantIDs)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
	assertLifecycleAgentStatePresent(t, h.cfg.AgentStore, testEnterpriseID)

	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins after team-key purge: err = %v, want 404 *Error", err)
	}
	if _, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testEnterpriseID); err != nil {
		t.Fatalf("ListAdmins for enterprise key after team-key purge: %v", err)
	}
}

func TestHandleLifecycleEvent_MultipleWorkspaceIDsPurgeEachID(t *testing.T) {
	const secondTeamID = "T_second"

	// Workspace-install lifecycle callbacks with multiple signed team
	// authorizations intentionally full-cascade every delivered team partition.
	// This fences that blast radius explicitly while #929 verifies real Grid
	// uninstall fan-out before broad prod rollout depends on it.
	h, provider, ts := newLifecycleTestHandler(t)
	ts.seedWorkspace(t, secondTeamID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)
	ts.seedPolicyAliasBindings(t, secondTeamID, "C_three", map[string]string{"jenkins": "r_ccc"})
	seedLifecycleAgentState(t, h.cfg.AgentStore, secondTeamID)

	_ = h.handleLifecycleEvent(context.Background(), &slackEventEnvelope{
		Type:         slackEnvelopeTypeEventCallback,
		TeamID:       testAdminTeamID,
		EnterpriseID: testEnterpriseID,
		Authorizations: []slackEventAuthorization{
			{TeamID: testAdminTeamID, EnterpriseID: testEnterpriseID},
			{TeamID: secondTeamID, EnterpriseID: testEnterpriseID},
		},
		EventID: "EvMultiWorkspace",
		Event:   slackInnerEvent{Type: slackEventTypeAppUninstalled},
	})
	h.Wait()

	wantIDs := testAdminTeamID + "," + secondTeamID
	if got := strings.Join(provider.deleteStateWorkspaceIDs, ","); got != wantIDs {
		t.Fatalf("DeleteWorkspaceState ids = %q, want %q", got, wantIDs)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, secondTeamID)

	for _, workspaceID := range []string{testAdminTeamID, secondTeamID} {
		_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), workspaceID)
		var ae *slackdata.Error
		if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
			t.Fatalf("ListAdmins(%q) after multi-id purge: err = %v, want 404 *Error", workspaceID, err)
		}
	}
}

func TestLifecycleWorkspaceIDs_NoAuthorizationPayloadUsesTeamBeforeEnterprise(t *testing.T) {
	env := &slackEventEnvelope{TeamID: " " + testAdminTeamID + " ", EnterpriseID: testEnterpriseID}

	wantIDs := testAdminTeamID
	if got := strings.Join(lifecycleWorkspaceIDs(env), ","); got != wantIDs {
		t.Fatalf("lifecycleWorkspaceIDs = %q, want %q", got, wantIDs)
	}

	enterpriseOnly := &slackEventEnvelope{EnterpriseID: testEnterpriseID}
	if got := strings.Join(lifecycleWorkspaceIDs(enterpriseOnly), ","); got != testEnterpriseID {
		t.Fatalf("lifecycleWorkspaceIDs(enterprise-only) = %q, want %q", got, testEnterpriseID)
	}
}

func TestLifecycleWorkspaceIDs_MalformedAuthorizationDoesNotWidenToEnterprisePurge(t *testing.T) {
	env := &slackEventEnvelope{
		TeamID:       testAdminTeamID,
		EnterpriseID: testEnterpriseID,
		Authorizations: []slackEventAuthorization{{
			EnterpriseID: testEnterpriseID,
		}},
	}

	resolution := resolveSlackEventPartitions(env)
	if got := strings.Join(resolution.lifecyclePurge, ","); got != testAdminTeamID {
		t.Fatalf("lifecycle purge ids(malformed auth) = %q, want %q", got, testAdminTeamID)
	}
	if got := strings.Join(resolution.lifecycleAgentStateOnly, ","); got != "" {
		t.Fatalf("lifecycle agent-state-only ids(malformed auth) = %q, want none", got)
	}
}

func TestLifecyclePurgeCutoffUsesOlderSlackEventTime(t *testing.T) {
	observedAt := time.Date(2026, 7, 8, 12, 30, 45, 999, time.UTC)
	eventAt := time.Date(2026, 7, 8, 12, 29, 0, 0, time.UTC)

	got := lifecyclePurgeCutoff(&slackEventEnvelope{EventTime: eventAt.Unix()}, observedAt)
	if !got.Equal(eventAt) {
		t.Fatalf("cutoff = %s, want event time %s", got, eventAt)
	}

	got = lifecyclePurgeCutoff(&slackEventEnvelope{EventTime: observedAt.Add(time.Minute).Unix()}, observedAt)
	if !got.Equal(observedAt) {
		t.Fatalf("future event cutoff = %s, want observed time %s", got, observedAt)
	}
}

func TestHandleLifecycleEvent_PassesEventCutoffToWorkspacePurge(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)
	observedAt := time.Date(2026, 7, 8, 12, 30, 45, 999, time.UTC)
	eventAt := time.Date(2026, 7, 8, 12, 29, 0, 0, time.UTC)
	h.now = func() time.Time { return observedAt }

	_ = h.handleLifecycleEvent(context.Background(), &slackEventEnvelope{
		Type:      slackEnvelopeTypeEventCallback,
		TeamID:    testAdminTeamID,
		EventID:   "EvCutoff",
		EventTime: eventAt.Unix(),
		Event:     slackInnerEvent{Type: slackEventTypeAppUninstalled},
	})
	h.Wait()

	if provider.deleteStateCalls != 1 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 1", provider.deleteStateCalls)
	}
	if !provider.deleteStateCutoff.Equal(eventAt) {
		t.Fatalf("delete cutoff = %s, want %s", provider.deleteStateCutoff, eventAt)
	}
}

func TestHandleLifecycleEvent_RetainsUnmarkedRowsForReconciliation(t *testing.T) {
	ts := newAdminTestServers(t)
	h := newAdminTestHandler(t, ts)
	workerErrors := make(chan error, 1)
	h.cfg.LifecyclePurgeQueue = &lifecycleQueueStub{enqueue: func(_ context.Context, job *LifecyclePurgeJob) error {
		h.Go(func() { workerErrors <- h.processLifecyclePurgeJob(h.baseCtx, job) })
		return nil
	}}
	provider := &recordingStateDeleter{recordingAuthProvider: recordingAuthProvider{apiKey: "test-key"}}
	h.cfg.AuthProvider = provider
	h.cfg.AgentStore = &slackdata.AgentStore{Client: newMemAgentDDB(), TableName: "agent_state"}

	eventAt := time.Date(2026, 7, 8, 12, 30, 45, 0, time.UTC)
	freshAt := eventAt.Add(100 * time.Millisecond)
	observedAt := eventAt.Add(500 * time.Millisecond)
	h.now = func() time.Time { return observedAt }
	h.cfg.AdminStore.Now = func() time.Time { return freshAt }

	if err := h.cfg.AdminStore.BindWorkspace(context.Background(), &slackdata.WorkspaceMapping{
		TeamID:  testAdminTeamID,
		OwnerID: testAdminUserID,
	}); err != nil {
		t.Fatalf("BindWorkspace fresh row: %v", err)
	}
	// Preserve ambiguous configuration from an old writer for operator recovery.
	if _, err := h.cfg.AdminStore.Client.PutItem(context.Background(), &dynamodb.PutItemInput{TableName: aws.String(h.cfg.AdminStore.ChannelPoliciesName), Item: map[string]ddbtypes.AttributeValue{"slack_team_id": &ddbtypes.AttributeValueMemberS{Value: testAdminTeamID}, "slack_channel_id": &ddbtypes.AttributeValueMemberS{Value: "C_fresh"}, "allowed_resource_ids": &ddbtypes.AttributeValueMemberSS{Value: []string{"r_fresh"}}}}); err != nil {
		t.Fatal(err)
	}

	_ = h.handleLifecycleEvent(context.Background(), &slackEventEnvelope{
		Type:      slackEnvelopeTypeEventCallback,
		TeamID:    testAdminTeamID,
		EventID:   "EvDelayedUninstall",
		EventTime: eventAt.Unix(),
		Event:     slackInnerEvent{Type: slackEventTypeAppUninstalled},
	})
	h.Wait()

	if provider.deleteStateCalls != lifecyclePurgeRetryAttempts {
		t.Fatalf("DeleteWorkspaceState calls = %d, want retry budget %d", provider.deleteStateCalls, lifecyclePurgeRetryAttempts)
	}
	workerErr := <-workerErrors
	var cleanup *slackdata.Error
	if !errors.As(workerErr, &cleanup) || cleanup.Code != "policy_purge_legacy_ownership_unknown" || lifecyclePurgeErrorIsNonRetryable(workerErr) {
		t.Fatalf("ambiguous legacy cleanup must remain retryable, got %v", workerErr)
	}
	_, admins, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
	if err != nil {
		t.Fatalf("ListAdmins after delayed purge = %v, want retained fresh mapping", err)
	}
	if !slices.Contains(admins, testAdminUserID) {
		t.Fatalf("admins after delayed purge = %v, want %q retained", admins, testAdminUserID)
	}
	allowed := physicalPolicyResources(context.Background(), t, h.cfg.AdminStore.Client, h.cfg.AdminStore.ChannelPoliciesName, testAdminTeamID, "C_fresh")
	if _, ok := allowed["r_fresh"]; !ok {
		t.Fatalf("fresh policy after delayed purge = %v, want r_fresh retained", allowed)
	}
}

func TestLifecycleWorkspaceIDs_PartialEnterpriseAuthorizationFallsBackToEnvelope(t *testing.T) {
	env := &slackEventEnvelope{
		TeamID:       testAdminTeamID,
		EnterpriseID: testEnterpriseID,
		Authorizations: []slackEventAuthorization{{
			IsEnterpriseInstall: true,
		}},
	}

	resolution := resolveSlackEventPartitions(env)
	if got := strings.Join(resolution.lifecyclePurge, ","); got != testEnterpriseID {
		t.Fatalf("lifecycle purge ids(partial enterprise auth) = %q, want %q", got, testEnterpriseID)
	}
	if got := strings.Join(resolution.lifecycleAgentStateOnly, ","); got != testAdminTeamID {
		t.Fatalf("lifecycle agent-state-only ids(partial enterprise auth) = %q, want %q", got, testAdminTeamID)
	}
}

func TestHandleLifecycleEvent_TokensRevokedPurgesWorkspace(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	w := httptest.NewRecorder()
	body := tokensRevokedBody(testAdminTeamID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	// A bot-token revoke is treated as an uninstall — the full purge runs.
	if provider.deleteStateCalls != 1 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 1 (bot tokens_revoked must purge)", provider.deleteStateCalls)
	}
}

func TestHandleLifecycleEvent_BotTokensRevokedWithRotationEnabledDoesNotPurgeWorkspace(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)
	h.cfg.SlackBotTokenRotationEnabled = true

	w := httptest.NewRecorder()
	body := tokensRevokedBody(testAdminTeamID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 when bot-token rotation is enabled", provider.deleteStateCalls)
	}
	assertLifecycleAgentStatePresent(t, h.cfg.AgentStore, testAdminTeamID)
	if _, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID); err != nil {
		t.Fatalf("ListAdmins after rotation tokens_revoked: %v", err)
	}
}

func TestHandleLifecycleEvent_UserTokensRevokedDoesNotPurgeWorkspace(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	w := httptest.NewRecorder()
	body := userTokensRevokedBody(testAdminTeamID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 for oauth-only tokens_revoked", provider.deleteStateCalls)
	}
}

func TestHandleLifecycleEvent_NoWorkspaceIDDoesNotPurge(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	w := httptest.NewRecorder()
	body := `{"type":"event_callback","api_app_id":"A1","event_id":"EvNoWorkspace","event":{"type":"app_uninstalled"}}`
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 without team_id/enterprise_id", provider.deleteStateCalls)
	}
}

// TestHandleLifecycleEvent_AckEvenWhenPurgeFails fences the "always 200" contract:
// a failing workspace_state delete must not change the ack Slack receives, or
// Slack would retry the delivery forever.
func TestHandleLifecycleEvent_AckEvenWhenPurgeFails(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	provider.deleteStateErr = errors.New("kms unavailable")
	// Also fail the channel_policies sweep (its Query) so the ack is proven to
	// survive failures across more than one table in the best-effort purge.
	ts.ddb.SetQueryErr(ts.tableNames.channelPolicy, errors.New("ddb query down"))

	w := httptest.NewRecorder()
	body := appUninstalledBody(testAdminTeamID)
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200 even when purge fails", w.Code)
	}
	h.Wait()

	// The async purge retries boundedly after failures; each attempt still reaches
	// the state delete, proving the ack-first path has a transient-failure retry
	// story without changing Slack's 200 response.
	if provider.deleteStateCalls != lifecyclePurgeRetryAttempts {
		t.Fatalf("DeleteWorkspaceState calls = %d, want %d retry attempts", provider.deleteStateCalls, lifecyclePurgeRetryAttempts)
	}
}

func TestRetryLifecyclePurgeStopsOnNonRetryableStoreError(t *testing.T) {
	var attempts int
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	_ = retryLifecyclePurge(context.Background(), log, "testPurge", func(*slog.Logger) error {
		attempts++
		return &slackdata.Error{
			StatusCode: http.StatusInternalServerError,
			Title:      "PurgeTeamChannelPolicies: queried row missing slack_channel_id",
		}
	})

	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 for non-retryable store-shape error", attempts)
	}
}

func TestWorkspaceStatePurgeCutoffUsesDDBProviderClock(t *testing.T) {
	providerNow := time.Date(2026, 7, 8, 13, 0, 0, 0, time.UTC)
	fallbackNow := providerNow.Add(-time.Hour)

	got := workspaceStatePurgeCutoff(&auth.DDBProvider{
		Now: func() time.Time { return providerNow },
	}, func() time.Time { return fallbackNow })

	if !got.Equal(providerNow) {
		t.Fatalf("workspaceStatePurgeCutoff = %s, want provider clock %s", got, providerNow)
	}
}

// TestSlashCommandUninstallPurgesWorkspace fences the `/qurl uninstall` extension:
// after the existing qURL-key delete, the command must also forget the workspace's
// mappings, policies, and agent state. The workspace_state ROW is deliberately
// exempt — see TestSlashCommandUninstallRetainsSlackBotToken — because the Slack
// app is still installed and its bot token is still the only way back to
// modals/DMs. DeleteAPIKey has already cleared the qURL columns from that row.
func TestSlashCommandUninstallPurgesWorkspace(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	resp := slashUninstallAsAdmin(t, h)

	// Existing behavior preserved: the qURL key delete still happens synchronously
	// (it gates the success reply).
	if provider.deleteCalls != 1 {
		t.Fatalf("DeleteAPIKey calls = %d, want 1", provider.deleteCalls)
	}
	// The full purge runs on a tracked async goroutine (off the slash ack's sync
	// budget); drain it before asserting the rest of the workspace is gone.
	h.Wait()
	// The workspace_state row survives: the Slack app is still installed.
	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 (slash uninstall must keep the still-valid bot token)", provider.deleteStateCalls)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
	// Success copy stays accurate (recordingAuthProvider's DeleteAPIKey returns
	// nil, and the upstream revoke degrades to local-only, so this is the
	// local-only disconnect reply).
	if !strings.Contains(resp[respFieldText], "disconnected from this workspace") {
		t.Fatalf("uninstall reply missing confirmation: %q", resp[respFieldText])
	}
	if !strings.Contains(resp[respFieldText], "Local Slack app data for this workspace is being cleared") {
		t.Fatalf("uninstall reply missing scheduled local Slack app data teardown: %q", resp[respFieldText])
	}
	if !strings.Contains(resp[respFieldText], "Slack features stay disconnected") {
		t.Fatalf("uninstall reply missing Slack reconnect impact: %q", resp[respFieldText])
	}

	// mappings + policies gone after the async purge.
	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins after uninstall: err = %v, want 404 *Error", err)
	}
	for _, ch := range []string{"C_one", "C_two"} {
		entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, ch)
		if err != nil {
			t.Fatalf("GetChannelPolicy(%q) after uninstall: %v", ch, err)
		}
		if len(entries) != 0 {
			t.Fatalf("GetChannelPolicy(%q) after uninstall = %v, want empty", ch, entries)
		}
	}
}

func TestSlashCommandUninstallGridOrgInstallPurgesTeamAndEnterpriseKeys(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	ts.seedWorkspace(t, testEnterpriseID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)
	seedLifecycleAgentState(t, h.cfg.AgentStore, testEnterpriseID)

	slashUninstallConfirmedForGrid(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{
		enterpriseID:        testEnterpriseID,
		isEnterpriseInstall: slackFormBoolTrue,
	})

	if provider.deleteCalls != 1 {
		t.Fatalf("DeleteAPIKey calls = %d, want 1", provider.deleteCalls)
	}
	if provider.deleteWorkspaceID != testAdminTeamID {
		t.Fatalf("DeleteAPIKey workspaceID = %q, want %q", provider.deleteWorkspaceID, testAdminTeamID)
	}
	h.Wait()

	// Neither partition's workspace_state row is deleted: both installs are live.
	if got := strings.Join(provider.deleteStateWorkspaceIDs, ","); got != "" {
		t.Fatalf("DeleteWorkspaceState ids = %q, want none (slash uninstall keeps still-valid bot tokens)", got)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testEnterpriseID)
	for _, workspaceID := range []string{testAdminTeamID, testEnterpriseID} {
		_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), workspaceID)
		var ae *slackdata.Error
		if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
			t.Fatalf("ListAdmins(%q) after Grid org uninstall: err = %v, want 404 *Error", workspaceID, err)
		}
	}
}

func TestSlashCommandUninstallGridWorkspaceInstallKeepsEnterpriseKey(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	ts.seedWorkspace(t, testEnterpriseID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)
	seedLifecycleAgentState(t, h.cfg.AgentStore, testEnterpriseID)

	slashUninstallConfirmedForGrid(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{
		enterpriseID:        testEnterpriseID,
		isEnterpriseInstall: "false",
	})
	h.Wait()

	// The team's row survives (Slack app still installed); the enterprise partition
	// was never in scope for a workspace-level install either way.
	if got := strings.Join(provider.deleteStateWorkspaceIDs, ","); got != "" {
		t.Fatalf("DeleteWorkspaceState ids = %q, want none (slash uninstall keeps the still-valid bot token)", got)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
	assertLifecycleAgentStatePresent(t, h.cfg.AgentStore, testEnterpriseID)
	if _, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testEnterpriseID); err != nil {
		t.Fatalf("ListAdmins for enterprise key after workspace-level uninstall: %v", err)
	}
}

func TestSlashCommandUninstallPurgesWorkspaceWhenAPIKeyAlreadyCleared(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)
	provider.deleteErr = auth.ErrWorkspaceNotConfigured

	resp := slashUninstallAsAdmin(t, h)

	if provider.deleteCalls != 1 {
		t.Fatalf("DeleteAPIKey calls = %d, want 1", provider.deleteCalls)
	}
	if !strings.Contains(resp[respFieldText], "isn't currently connected") {
		t.Fatalf("uninstall reply missing not-connected message: %q", resp[respFieldText])
	}
	if !strings.Contains(resp[respFieldText], "Local Slack app data for this workspace is being cleared") {
		t.Fatalf("uninstall reply missing scheduled local Slack app data teardown: %q", resp[respFieldText])
	}
	if !strings.Contains(resp[respFieldText], "Slack features stay disconnected") {
		t.Fatalf("uninstall reply missing Slack reconnect impact: %q", resp[respFieldText])
	}
	h.Wait()
	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 (already-cleared uninstall still keeps the bot token)", provider.deleteStateCalls)
	}
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)

	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins after already-cleared uninstall: err = %v, want 404 *Error", err)
	}
	for _, ch := range []string{"C_one", "C_two"} {
		entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, ch)
		if err != nil {
			t.Fatalf("GetChannelPolicy(%q) after already-cleared uninstall: %v", ch, err)
		}
		if len(entries) != 0 {
			t.Fatalf("GetChannelPolicy(%q) after already-cleared uninstall = %v, want empty", ch, entries)
		}
	}
}

// TestHandleEvent_NonLifecycleEventNotPurged fences the router: an ordinary
// event_callback (e.g. an app_mention) must NOT trigger a workspace purge.
func TestHandleEvent_NonLifecycleEventNotPurged(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	w := httptest.NewRecorder()
	// app_mention is a non-lifecycle event_callback. The agent is unwired here, so
	// handleAgentEvent no-ops; the key assertion is that no purge fires.
	body := `{"type":"event_callback","team_id":"` + testAdminTeamID + `","event_id":"EvMention","event":{"type":"app_mention","user":"U2","channel":"C1","ts":"1.1","text":"hi"}}`
	h.ServeHTTP(w, newSignedRequest(t, pathSlackEvents, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("ack code = %d, want 200", w.Code)
	}
	h.Wait()

	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 for a non-lifecycle event", provider.deleteStateCalls)
	}
}

// TestSlashCommandUninstallRetainsSlackBotToken fences the boundary between the
// two teardown signals, which are NOT interchangeable:
//
//   - app_uninstalled / tokens_revoked: Slack removed the app. The bot token is
//     already dead, so the whole workspace_state row goes (Marketplace
//     "uninstall forgets the token").
//   - `/qurl uninstall`: the Slack app is STILL installed. Its bot token is still
//     valid and is the only credential that can open modals, DM, or publish App
//     Home. DeleteAPIKey has already removed the qURL columns, so deleting the
//     rest of the row only strands the workspace: nothing reachable from inside
//     Slack can rewrite a bot token (slackinstall.Callback is the sole writer, and
//     it needs a fresh Slack app authorization).
//
// Regression: the slash path used to share purgeWorkspace's full-row delete with
// the lifecycle path, which bricked every bot-token-backed flow after an
// uninstall→setup cycle while `/qurl setup` reported success.
func TestSlashCommandUninstallRetainsSlackBotToken(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	resp := slashUninstallAsAdmin(t, h)

	// The qURL key delete still gates the reply and still happens.
	if provider.deleteCalls != 1 {
		t.Fatalf("DeleteAPIKey calls = %d, want 1", provider.deleteCalls)
	}
	h.Wait()

	// The safety invariant that makes retaining the row acceptable: the row that
	// survives holds NO qURL credential. DeleteAPIKey stripped those columns
	// before the purge ran, so a retained row is not a retained secret.
	if _, err := h.cfg.AuthProvider.APIKey(context.Background(), testAdminTeamID); !errors.Is(err, auth.ErrWorkspaceNotConfigured) {
		t.Fatalf("APIKey after disconnect: err = %v, want ErrWorkspaceNotConfigured — the retained row must hold no qURL credential", err)
	}

	// The load-bearing assertion: the Slack bot token survives a slash uninstall.
	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0: `/qurl uninstall` leaves the Slack app installed, so deleting its still-valid bot token strands the workspace with no in-Slack recovery", provider.deleteStateCalls)
	}

	// Everything that is NOT install-scoped still gets forgotten, so the
	// disconnect is still a real disconnect.
	assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
	_, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
	var ae *slackdata.Error
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusNotFound {
		t.Fatalf("ListAdmins after uninstall: err = %v, want 404 *Error", err)
	}
	for _, ch := range []string{"C_one", "C_two"} {
		entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, ch)
		if err != nil {
			t.Fatalf("GetChannelPolicy(%q) after uninstall: %v", ch, err)
		}
		if len(entries) != 0 {
			t.Fatalf("GetChannelPolicy(%q) after uninstall = %v, want empty", ch, entries)
		}
	}
	if !strings.Contains(resp[respFieldText], "disconnected from this workspace") {
		t.Fatalf("uninstall reply missing confirmation: %q", resp[respFieldText])
	}
}

// TestPurgeWorkspaceScopeControlsWorkspaceStateDelete exercises purgeWorkspace
// directly on both scopes, rather than only reaching them through the lifecycle
// and slash handlers. It is the narrowest statement of the invariant this fix
// introduced: the scope, and nothing else, decides whether the bot token row is
// deleted. The rest of the cascade runs either way.
func TestPurgeWorkspaceScopeControlsWorkspaceStateDelete(t *testing.T) {
	for _, tc := range []struct {
		name            string
		scope           purgeScope
		wantStateDelete int
	}{
		{"full deletes the row", purgeScopeFull, 1},
		{"disconnect retains the row", purgeScopeDisconnect, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, provider, _ := newLifecycleTestHandler(t)
			if err := h.purgeWorkspace(context.Background(), slog.Default(), testAdminTeamID, fixedNow, tc.scope); err != nil {
				t.Fatalf("purgeWorkspace(%v): %v", tc.scope, err)
			}
			if provider.deleteStateCalls != tc.wantStateDelete {
				t.Fatalf("DeleteWorkspaceState calls = %d, want %d", provider.deleteStateCalls, tc.wantStateDelete)
			}
			// Both scopes still forget the non-install-scoped data.
			assertLifecycleAgentStatePurged(t, h.cfg.AgentStore, testAdminTeamID)
		})
	}
}

// TestSlashCommandUninstallBareVerbOnlyConfirms is the guard on the two-step
// gate. The teardown clears the admin roster, the per-channel resource access
// set, and every channel alias from tables that have no restore path, so the
// bare verb must be inert: it renders a confirmation card and nothing else.
func TestSlashCommandUninstallBareVerbOnlyConfirms(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{})
	if !ok {
		t.Fatalf("bare verb did not render a confirm button; got %q", value)
	}
	h.Wait()

	if provider.deleteCalls != 0 {
		t.Fatalf("DeleteAPIKey calls = %d, want 0: the bare verb must not disconnect anything", provider.deleteCalls)
	}
	if provider.deleteStateCalls != 0 {
		t.Fatalf("DeleteWorkspaceState calls = %d, want 0 on the bare verb", provider.deleteStateCalls)
	}
	if _, _, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID); err != nil {
		t.Fatalf("ListAdmins after the bare verb: %v, want the roster intact", err)
	}
	entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, "C_one")
	if err != nil {
		t.Fatalf("GetChannelPolicy after the bare verb: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("channel policy was purged by the bare verb; it must only confirm")
	}
}

// TestUninstallConfirmBlocksStateWhatIsClearedAndKept pins the card's copy. The
// card is the only place a workspace learns what it is about to lose, and that
// "uninstall" does NOT delete their protected resources.
func TestUninstallConfirmBlocksStateWhatIsClearedAndKept(t *testing.T) {
	rendered, err := json.Marshal(uninstallConfirmBlocks(commandUser, []string{testAdminTeamID}, time.Now()))
	if err != nil {
		t.Fatalf("marshal confirm blocks: %v", err)
	}
	got := string(rendered)
	for _, want := range []string{
		"Admin list",
		"Channel access",
		"Channel aliases",
		"channel access and aliases must be set up again",
		"not* affected", // resources survive
		"--rotate",      // the non-destructive alternative
		uninstallConfirmActionID,
		strconv.FormatInt(int64(uninstallConfirmTTL/time.Minute), 10) + " minutes",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("confirmation card missing %q: %s", want, got)
		}
	}
	// Slack must render a confirm dialog on the destructive button, or the card
	// is just a button with extra words.
	if !strings.Contains(got, `"confirm"`) || !strings.Contains(got, `"danger"`) {
		t.Fatalf("confirmation card is missing the danger confirm dialog: %s", got)
	}
}

// TestUninstallConfirmClickRequiresAdmin keeps the click itself as the mutation
// boundary: rendering a button must never be what authorizes the teardown.
func TestUninstallConfirmClickRequiresAdmin(t *testing.T) {
	h, provider, _ := newLifecycleTestHandler(t)

	value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{})
	if !ok {
		t.Fatalf("bare verb did not render a confirm button; got %q", value)
	}

	captured := &capturedResponseURL{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		captured.record(b)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	// A different user replays the card's button.
	body := exposeBlockActionsBodyWithEnterprise(t, testAdminTeamID, "", "USTRANGER000", testExposeChannel, srv.URL, uninstallConfirmActionID, value)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("click ack = %d, want 200", w.Code)
	}
	got := parseSlackText(t, captured.waitForBody(t, 2*time.Second))
	if !strings.Contains(got, "can disconnect it") {
		t.Fatalf("non-admin click reply = %q, want the admin-or-owner refusal", got)
	}
	h.Wait()
	if provider.deleteCalls != 0 {
		t.Fatalf("DeleteAPIKey calls = %d, want 0 for a non-admin click", provider.deleteCalls)
	}
}

// Old cards can be clicked after a deployment disables credential deletion.
func TestUninstallConfirmClickRechecksAvailability(t *testing.T) {
	for _, mode := range []string{"missing provider", "read-only provider", "missing admin store"} {
		t.Run(mode, func(t *testing.T) {
			h, provider, _ := newLifecycleTestHandler(t)
			value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{})
			if !ok {
				t.Fatal("confirmation card missing")
			}
			switch mode {
			case "missing provider":
				h.cfg.AuthProvider = nil
			case "read-only provider":
				provider.deleteUnsupported = true
			case "missing admin store":
				h.cfg.AdminStore = nil
			}
			captured := &capturedResponseURL{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				captured.record(b)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)
			body := exposeBlockActionsBodyWithEnterprise(t, testAdminTeamID, "", testAdminUserID, testExposeChannel, srv.URL, uninstallConfirmActionID, value)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
			if w.Code != http.StatusOK {
				t.Fatalf("click ack = %d", w.Code)
			}
			got := parseSlackText(t, captured.waitForBody(t, 2*time.Second))
			h.Wait()
			if !strings.Contains(got, "not available") {
				t.Fatalf("reply = %q, want unavailable", got)
			}
			if provider.deleteCalls != 0 || provider.deleteStateCalls != 0 {
				t.Fatal("unavailable disconnect deleted workspace data")
			}
		})
	}
}

// TestUninstallPurgeIDsForClickRejectsForeignPartitions pins the validation on
// the echoed button value: a card can only ever purge partitions the clicking
// interaction is itself authenticated for.
func TestUninstallPurgeIDsForClickRejectsForeignPartitions(t *testing.T) {
	got, dropped := uninstallPurgeIDsForClick("T_team,E_GRID,T_SOMEONE_ELSE", "T_team", "E_GRID")
	if strings.Join(got, ",") != "T_team,E_GRID" {
		t.Fatalf("purge ids = %v, want the foreign partition dropped", got)
	}
	if strings.Join(dropped, ",") != "T_SOMEONE_ELSE" {
		t.Fatalf("dropped = %v, want the foreign partition reported so it can be logged", dropped)
	}

	// An empty or fully-foreign value still purges the caller's own team.
	if got, _ := uninstallPurgeIDsForClick("T_SOMEONE_ELSE", "T_team", ""); strings.Join(got, ",") != "T_team" {
		t.Fatalf("purge ids = %v, want a fallback to the payload team", got)
	}

	// The Grid case the review flagged: an org install whose CLICK payload omits
	// the enterprise object. The enterprise partition is dropped (fail-safe:
	// under-purge, never cross-workspace), and it is reported so the handler can
	// warn instead of silently reporting a complete teardown.
	got, dropped = uninstallPurgeIDsForClick("T_team,E_GRID", "T_team", "")
	if strings.Join(got, ",") != "T_team" {
		t.Fatalf("purge ids = %v, want only the authenticated team", got)
	}
	if strings.Join(dropped, ",") != "E_GRID" {
		t.Fatalf("dropped = %v, want the enterprise partition reported", dropped)
	}
}

// TestUninstallConfirmDroppedPartitionStillTearsDownSurvivingIDs covers the path
// the pure-function test cannot: an Enterprise Grid org install whose CLICK
// payload omits the enterprise object. The teardown must still complete on the
// partition the click IS authenticated for, and the admin must be told that
// something was left behind rather than reading a clean success.
func TestUninstallConfirmDroppedPartitionStillTearsDownSurvivingIDs(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	ts.seedWorkspace(t, testEnterpriseID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)

	// Slash runs as a Grid org install, so the card records team + enterprise.
	value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{
		enterpriseID:        testEnterpriseID,
		isEnterpriseInstall: slackFormBoolTrue,
	})
	if !ok {
		t.Fatalf("bare verb did not render a confirm button; got %q", value)
	}
	if !strings.Contains(value, testEnterpriseID) {
		t.Fatalf("card value = %q, want it to carry the enterprise partition", value)
	}

	captured := &capturedResponseURL{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		captured.record(b)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	// …but the click arrives WITHOUT the enterprise object.
	body := exposeBlockActionsBodyWithEnterprise(t, testAdminTeamID, "", testAdminUserID, testExposeChannel, srv.URL, uninstallConfirmActionID, value)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("click ack = %d, want 200", w.Code)
	}
	got := parseSlackText(t, captured.waitForBody(t, 2*time.Second))
	h.Wait()

	// The authenticated partition is still torn down — under-purge, not no-purge.
	if provider.deleteCalls != 1 {
		t.Fatalf("DeleteAPIKey calls = %d, want 1: the surviving partition must still be disconnected", provider.deleteCalls)
	}
	if !strings.Contains(got, "disconnected from this workspace") {
		t.Fatalf("reply = %q, want the disconnect confirmation", got)
	}
	// …and the admin is told that something was left behind.
	if !strings.Contains(got, "could not be verified from this click") {
		t.Fatalf("reply = %q, want the left-behind-data caveat", got)
	}
}

// TestUninstallConfirmRefusedClickReportsNoCleanup pins finding #1's fix: a
// refused click must not raise the operator's cleanup signal, because no
// teardown ran and there is nothing to clean up.
func TestUninstallConfirmRefusedClickReportsNoCleanup(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	ts.seedWorkspace(t, testEnterpriseID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)

	value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{
		enterpriseID:        testEnterpriseID,
		isEnterpriseInstall: slackFormBoolTrue,
	})
	if !ok {
		t.Fatalf("bare verb did not render a confirm button; got %q", value)
	}

	captured := &capturedResponseURL{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		captured.record(b)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	// A non-admin replays the card, and the click also drops the enterprise id.
	body := exposeBlockActionsBodyWithEnterprise(t, testAdminTeamID, "", "USTRANGER000", testExposeChannel, srv.URL, uninstallConfirmActionID, value)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("click ack = %d, want 200", w.Code)
	}
	got := parseSlackText(t, captured.waitForBody(t, 2*time.Second))
	h.Wait()

	if provider.deleteCalls != 0 {
		t.Fatalf("DeleteAPIKey calls = %d, want 0 for a refused click", provider.deleteCalls)
	}
	if !strings.Contains(got, "can disconnect it") {
		t.Fatalf("reply = %q, want the admin-or-owner refusal", got)
	}
	// No teardown ran, so the admin must NOT be told data was left behind.
	if strings.Contains(got, "could not be verified from this click") {
		t.Fatalf("refused click leaked the left-behind-data caveat: %q", got)
	}
}

func TestUninstallConfirmFailedTeardownReportsNoCleanup(t *testing.T) {
	h, provider, ts := newLifecycleTestHandler(t)
	provider.deleteErr = errors.New("storage unavailable")
	ts.seedWorkspace(t, testEnterpriseID, testAdminOwnerID, testAdminUserID, testWorkspaceConfiguredAt)

	value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{
		enterpriseID:        testEnterpriseID,
		isEnterpriseInstall: slackFormBoolTrue,
	})
	if !ok {
		t.Fatalf("bare verb did not render a confirm button; got %q", value)
	}

	captured := &capturedResponseURL{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		captured.record(b)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	// An authorized click drops the enterprise id, but storage prevents teardown.
	body := exposeBlockActionsBodyWithEnterprise(t, testAdminTeamID, "", testAdminUserID, testExposeChannel, srv.URL, uninstallConfirmActionID, value)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
	if w.Code != http.StatusOK {
		t.Fatalf("click ack = %d, want 200", w.Code)
	}
	got := parseSlackText(t, captured.waitForBody(t, 2*time.Second))
	h.Wait()

	if provider.deleteCalls != 1 {
		t.Fatalf("DeleteAPIKey calls = %d, want 1 for an authorized click", provider.deleteCalls)
	}
	if !strings.Contains(got, "could not disconnect") {
		t.Fatalf("reply = %q, want the disconnect failure", got)
	}
	// No teardown ran, so the admin must NOT be told data was left behind.
	if strings.Contains(got, "could not be verified from this click") {
		t.Fatalf("failed teardown leaked the left-behind-data caveat: %q", got)
	}
}

func TestUninstallConfirmClickFreshness(t *testing.T) {
	for _, tc := range []struct {
		name       string
		expiresIn  time.Duration
		rawValue   string
		wantDelete bool
		stranger   bool
	}{
		{name: "last valid second", expiresIn: time.Second, wantDelete: true},
		{name: "expiry boundary"},
		{name: "expired", expiresIn: -time.Second},
		{name: "expired stranger", expiresIn: -time.Second, stranger: true},
		{name: "future clock outside allowance", expiresIn: uninstallConfirmTTL + uninstallConfirmClockSkew + time.Second},
		{name: "legacy card", rawValue: testAdminTeamID},
		{name: "malformed expiry", rawValue: "not-a-time|" + testAdminTeamID},
		{name: "oversized expiry", rawValue: "9223372036854775808|" + testAdminTeamID},
		{name: "empty scope", rawValue: "1776686700|"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, provider, _ := newLifecycleTestHandler(t)
			value, ok := uninstallConfirmButtonValue(t, h, testAdminTeamID, testAdminUserID, uninstallGridContext{})
			if !ok {
				t.Fatal("missing confirmation card")
			}
			scope, fresh := uninstallConfirmationScope(value, fixedNow)
			if !fresh || scope != testAdminTeamID {
				t.Fatalf("new card = %q, want fresh team-scoped confirmation", value)
			}
			// A fresh signed click can carry a card rendered long before the click.
			value = strconv.FormatInt(fixedNow.Add(tc.expiresIn).Unix(), 10) + "|" + scope
			if tc.rawValue != "" {
				value = tc.rawValue
			}
			wantOwner, wantAdmins, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
			if err != nil {
				t.Fatal(err)
			}
			userID := testAdminUserID
			if tc.stranger {
				userID = "USTRANGER000"
			}
			captured := &capturedResponseURL{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				captured.record(b)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)
			body := exposeBlockActionsBodyWithEnterprise(t, testAdminTeamID, "", userID, testExposeChannel, srv.URL, uninstallConfirmActionID, value)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, newSignedRequest(t, pathSlackInteractions, body, body))
			if w.Code != http.StatusOK {
				t.Fatalf("click ack = %d, want 200", w.Code)
			}
			reply := parseSlackText(t, captured.waitForBody(t, 2*time.Second))
			h.Wait()
			if tc.wantDelete {
				if provider.deleteCalls != 1 {
					t.Fatalf("DeleteAPIKey calls = %d, want 1", provider.deleteCalls)
				}
				return
			}
			if provider.deleteCalls != 0 || provider.deleteStateCalls != 0 {
				t.Fatal("invalid confirmation deleted workspace data")
			}
			wantReply := "confirmation has expired"
			if tc.stranger {
				wantReply = "can disconnect it"
			}
			if !strings.Contains(reply, wantReply) {
				t.Fatalf("reply = %q, want %q", reply, wantReply)
			}
			owner, admins, err := h.cfg.AdminStore.ListAdmins(context.Background(), testAdminTeamID)
			if err != nil || owner != wantOwner || !slices.Equal(admins, wantAdmins) {
				t.Fatalf("admin roster changed: owner=%q admins=%v err=%v", owner, admins, err)
			}
			entries, err := h.cfg.AdminStore.GetChannelPolicy(context.Background(), testAdminTeamID, "C_one")
			if err != nil || len(entries) == 0 {
				t.Fatalf("channel policy changed: entries=%v err=%v", entries, err)
			}
			assertLifecycleAgentStatePresent(t, h.cfg.AgentStore, testAdminTeamID)
		})
	}
}

func TestAgentPurgeContextErrorsReachLifecycleClassifier(t *testing.T) {
	for _, name := range []string{"canceled", "deadline"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			want := context.Canceled
			if name == "deadline" {
				cancel()
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				want = context.DeadlineExceeded
			} else {
				cancel()
			}
			defer cancel()
			h := &Handler{cfg: Config{AgentStore: &slackdata.AgentStore{Client: newMemAgentDDB(), TableName: "agent_state"}}}
			err := h.purgeAgentStatePartition(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), testAdminTeamID)
			if !errors.Is(err, want) {
				t.Fatalf("purge error = %v, want %v", err, want)
			}
			if lifecyclePurgeErrorIsNonRetryable(err) {
				t.Fatalf("context error was classified as permanent: %v", err)
			}
		})
	}
}
