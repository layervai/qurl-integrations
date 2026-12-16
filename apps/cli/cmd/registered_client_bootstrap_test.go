package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	qurl "github.com/layervai/qurl-go/qurl"

	qurlapi "github.com/layervai/qurl-integrations/apps/cli/internal/api"
	"github.com/layervai/qurl-integrations/apps/cli/internal/apitest"
	"github.com/layervai/qurl-integrations/apps/cli/internal/auth"
	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/output"
)

type bootstrapAgentStateStore struct {
	state   *qurl.AgentState
	loadErr error
}

func (s *bootstrapAgentStateStore) LoadAgentState(context.Context) (*qurl.AgentState, error) {
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	if s.state == nil {
		return nil, nil //nolint:nilnil // The test pins whoami's guard for a store that reports no state.
	}
	stateCopy := *s.state
	registeredAt := *s.state.RegisteredAt
	stateCopy.RegisteredAt = &registeredAt
	assignment := *s.state.Assignment
	stateCopy.Assignment = &assignment
	return &stateCopy, nil
}

func (*bootstrapAgentStateStore) SaveAgentState(context.Context, *qurl.AgentState) error {
	return errors.New("registered bootstrap client unexpectedly saved state")
}

type bootstrapNativeRuntime struct {
	store                             qurl.AgentStateStore
	recoverDeviceAuthorizationFailure func(context.Context, int, string, func(context.Context) (string, error)) error
	closed                            bool
	closeErr                          error
}

// ownerOnlyTestShareRegistry keeps the registered-device ownership seam
// hermetic and independent of filesystem state on every platform.
type ownerOnlyTestShareRegistry struct {
	ownerID          string
	bindRaceWinnerID string
	bindCalls        int
}

func (r *ownerOnlyTestShareRegistry) BindOwner(_ context.Context, ownerID string) error {
	r.bindCalls++
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return errors.New("test owner ID is empty")
	}
	if r.bindRaceWinnerID != "" {
		r.ownerID = r.bindRaceWinnerID
		return connectorstate.ErrLocalShareOwnerConflict
	}
	if r.ownerID != "" && r.ownerID != ownerID {
		return errors.New("test owner ID changed")
	}
	r.ownerID = ownerID
	return nil
}

func (r *ownerOnlyTestShareRegistry) OwnerID(context.Context) (ownerID string, present bool, err error) {
	return r.ownerID, r.ownerID != "", nil
}

func (*ownerOnlyTestShareRegistry) Get(context.Context, string) (*connectorstate.LocalShare, error) {
	return nil, errors.New("unexpected test registry Get")
}

func (*ownerOnlyTestShareRegistry) Put(context.Context, *connectorstate.LocalShare) error {
	return errors.New("unexpected test registry Put")
}

func (*ownerOnlyTestShareRegistry) ValidateTarget(context.Context, string, *connectorstate.LocalTarget) error {
	return nil
}

func (*ownerOnlyTestShareRegistry) SetDesired(context.Context, string, string, uint64) (*connectorstate.LocalShare, error) {
	return nil, errors.New("unexpected test registry SetDesired")
}

func (*ownerOnlyTestShareRegistry) Retarget(context.Context, string, *connectorstate.LocalTarget, uint64) (*connectorstate.LocalShare, error) {
	return nil, errors.New("unexpected test registry Retarget")
}

func (*ownerOnlyTestShareRegistry) DisableAtCurrentEpoch(context.Context, string, uint64) (*connectorstate.LocalShare, error) {
	return nil, errors.New("unexpected test registry DisableAtCurrentEpoch")
}

func (*ownerOnlyTestShareRegistry) Delete(context.Context, string) error {
	return errors.New("unexpected test registry Delete")
}

func (r *bootstrapNativeRuntime) Handoff() (qurl.AgentStateStore, error) { return r.store, nil }
func (r *bootstrapNativeRuntime) RecoverCredentialAfterDeviceAuthorizationFailure(
	ctx context.Context, statusCode int, problemCode string, provider func(context.Context) (string, error),
) error {
	if r.recoverDeviceAuthorizationFailure == nil {
		return errors.New("unexpected registered-device authorization recovery")
	}
	return r.recoverDeviceAuthorizationFailure(ctx, statusCode, problemCode, provider)
}
func (r *bootstrapNativeRuntime) Close() error {
	r.closed = true
	return r.closeErr
}

func bootstrapRegisteredState(t *testing.T) *qurl.AgentState {
	t.Helper()
	private, err := ecdh.X25519().GenerateKey(bytes.NewReader(bytes.Repeat([]byte{0x37}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Round(time.Second)
	return &qurl.AgentState{
		AgentID: "agent-durable-01", PrivateKeyB64: base64.StdEncoding.EncodeToString(private.Bytes()),
		PublicKeyB64: base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()), SchemaVersion: 7,
		RegisteredAt: &now, DeviceAPIKey: "lv_live_AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8",
		DeviceAPIKeyID: "key_AbCdEf123456", EnrollmentCredentialKind: "bootstrap",
		Assignment: &qurl.AgentAssignment{CellID: "cell-01", AssignmentGeneration: 7, EndpointRevision: 1,
			LeaseExpiresAt: now.Add(time.Hour), Endpoint: qurl.NHPUDPEndpoint{Host: "cell0.nhp.layerv.ai", Port: 443,
				ServerPublicKeyB64: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x52}, 32))}},
	}
}

func bootstrapGlobalOpts(t *testing.T, endpoint string, runtime *bootstrapNativeRuntime) *globalOpts {
	t.Helper()
	stateDir := connectorStateTestDir(t)
	registry := &ownerOnlyTestShareRegistry{}
	return &globalOpts{
		resolvedEndpoint:    endpoint,
		resolvedSupervision: connectorstate.RuntimeSupervisionNative,
		version:             "bootstrap-test",
		lookupEnv: func(string) (string, bool) {
			t.Fatal("warm registered-device open read an account credential")
			return "", false
		},
		resolveShareStateDir: func(string) (string, error) { return stateDir, nil },
		resolveHubBootstrap:  func() (qurl.HubBootstrap, error) { return qurl.HubBootstrap{}, nil },
		openShareRegistry: func(string) (localShareRegistry, error) {
			return registry, nil
		},
		openNativeRuntime: func(context.Context, connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error) {
			return runtime, nil
		},
	}
}

func TestOpenNativeRegisteredClient_OneTimeAccountEnrollment(t *testing.T) {
	const agentEnrollmentToken = "lv_test_AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	srv := apitest.NewServer(t)
	expires := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	var idempotencyKeys []string
	srv.ScriptRepeat(http.MethodPost, "/v1/api-keys", 2, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAPIKey {
			t.Errorf("enrollment authorization = %q", got)
		}
		idempotencyKeys = append(idempotencyKeys, r.Header.Get("Idempotency-Key"))
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if got := body["target"]; got != "agent" {
			t.Errorf("target = %v, want agent", got)
		}
		if _, present := body["claims"]; present {
			t.Error("unbound device enrollment must omit claims")
		}
		if _, present := body["scopes"]; present {
			t.Error("device enrollment must not request caller-selected scopes")
		}
		apitest.WriteEnvelope(t, w, http.StatusCreated, map[string]any{
			"api_key": agentEnrollmentToken, "key_id": "key_enrollment01",
			"kind": "enrollment_token", "target": "agent", "claims": []any{},
			"status": "active", "expires_at": expires,
		}, nil)
	})

	runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: bootstrapRegisteredState(t)}}
	opts := bootstrapGlobalOpts(t, srv.URL, runtime)
	account, err := opts.apiClient(testAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	accountIdentity, err := account.Me(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	opts.openNativeRuntime = func(ctx context.Context, cfg connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error) {
		if cfg.ClientBaseURL != srv.URL || cfg.AgentID != connectorstate.ConfiguredAgentID() {
			t.Errorf("native config base/agent = %q/%q", cfg.ClientBaseURL, cfg.AgentID)
		}
		if cfg.Version != "bootstrap-test+cli" {
			t.Errorf("native config version = %q, want %q", cfg.Version, "bootstrap-test+cli")
		}
		for range 2 {
			credential, providerErr := cfg.EnrollmentCredentialProvider(ctx, qurl.AgentEnrollmentCredentialRequest{AgentID: "agent-durable-01"})
			if providerErr != nil || credential != agentEnrollmentToken {
				t.Fatalf("enrollment provider = %q, %v", credential, providerErr)
			}
		}
		recoveryCredential, providerErr := cfg.RecoveryCredentialProvider(ctx)
		if providerErr != nil || recoveryCredential != testAPIKey {
			t.Fatalf("recovery provider = %q, %v; want the explicit login account key", recoveryCredential, providerErr)
		}
		return runtime, nil
	}

	client, deviceIdentity, err := opts.openNativeRegisteredClient(context.Background(), account, testAPIKey, accountIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if client == nil || deviceIdentity.OwnerID != accountIdentity.OwnerID {
		t.Fatalf("registered identity = %#v", deviceIdentity)
	}
	if len(idempotencyKeys) != 2 || idempotencyKeys[0] != idempotencyKeys[1] {
		t.Fatalf("idempotency keys = %q, want one attempt-scoped value reused twice", idempotencyKeys)
	}
	decodedIdempotency, err := hex.DecodeString(idempotencyKeys[0])
	if err != nil || len(decodedIdempotency) != 32 {
		t.Fatalf("idempotency key = %q, want 32 random bytes in hex: %v", idempotencyKeys[0], err)
	}
	for _, request := range srv.Requests() {
		if strings.Contains(request.Header.Get("Authorization"), agentEnrollmentToken) {
			t.Error("one-shot enrollment credential reached the REST surface")
		}
	}
	if err := opts.closeAPIClient(); err != nil {
		t.Fatal(err)
	}
	if !runtime.closed {
		t.Error("native runtime was not closed")
	}
}

func TestOpenNativeRegisteredClient_WarmOpenDoesNotReadAccountKey(t *testing.T) {
	srv := apitest.NewServer(t)
	state := bootstrapRegisteredState(t)
	runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: state}}
	opts := bootstrapGlobalOpts(t, srv.URL, runtime)
	client, identity, err := opts.openNativeRegisteredClient(context.Background(), nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opts.closeAPIClient() }()
	if client == nil || identity == nil || identity.OwnerID != apitest.MeOwnerID {
		t.Fatalf("warm registered identity = %#v", identity)
	}
	if opts.nativeStateStore != runtime.store {
		t.Fatalf("registered open kept store %v, want the handed-off %v", opts.nativeStateStore, runtime.store)
	}
	if len(srv.Requests()) != 1 || srv.Requests()[0].Header.Get("Authorization") != "Bearer "+bootstrapRegisteredState(t).DeviceAPIKey {
		t.Fatalf("warm open requests = %+v", srv.Requests())
	}
}

func TestOpenNativeRegisteredClient_ExplicitLoginRepairsWarmDeviceAuthorizationOnce(t *testing.T) {
	srv := apitest.NewServer(t)
	srv.Script(http.MethodGet, "/v1/me", apitest.HandlerAPIKeyInvalid401(t))
	state := bootstrapRegisteredState(t)
	oldDeviceKey := state.DeviceAPIKey
	replacementDeviceKey := "lv_live_" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x38}, 32))
	runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: state}}
	recoveryCalls := 0
	providerCalls := 0
	runtime.recoverDeviceAuthorizationFailure = func(
		ctx context.Context, statusCode int, problemCode string, provider func(context.Context) (string, error),
	) error {
		recoveryCalls++
		if statusCode != http.StatusUnauthorized || problemCode != "api_key_invalid" {
			t.Fatalf("device rejection = HTTP %d / %q", statusCode, problemCode)
		}
		credential, err := provider(ctx)
		providerCalls++
		if err != nil || credential != testAPIKey {
			t.Fatalf("validated recovery credential = %q, %v", credential, err)
		}
		state.DeviceAPIKey = replacementDeviceKey
		return nil
	}
	opts := bootstrapGlobalOpts(t, srv.URL, runtime)
	account, err := opts.apiClient(testAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	accountIdentity := &qurlapi.Identity{OwnerID: apitest.MeOwnerID}
	client, identity, err := opts.openNativeRegisteredClient(context.Background(), account, testAPIKey, accountIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if client == nil || identity == nil || identity.OwnerID != accountIdentity.OwnerID {
		t.Fatalf("repaired registered identity = %#v", identity)
	}
	if recoveryCalls != 1 || providerCalls != 1 {
		t.Fatalf("repair calls recovery/provider=%d/%d, want 1/1", recoveryCalls, providerCalls)
	}
	requests := srv.Requests()
	if len(requests) != 2 {
		t.Fatalf("device identity requests = %d, want initial request plus one retry", len(requests))
	}
	if got := requests[0].Header.Get("Authorization"); got != "Bearer "+oldDeviceKey {
		t.Fatalf("initial device authorization = %q", got)
	}
	if got := requests[1].Header.Get("Authorization"); got != "Bearer "+replacementDeviceKey {
		t.Fatalf("retried device authorization = %q", got)
	}
	if err := opts.closeAPIClient(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenNativeRegisteredClient_ExplicitLoginDoesNotLoopAfterRetryRejection(t *testing.T) {
	srv := apitest.NewServer(t)
	srv.ScriptRepeat(http.MethodGet, "/v1/me", 2, apitest.HandlerAPIKeyInvalid401(t))
	runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: bootstrapRegisteredState(t)}}
	recoveryCalls := 0
	providerCalls := 0
	runtime.recoverDeviceAuthorizationFailure = func(
		ctx context.Context, statusCode int, problemCode string, provider func(context.Context) (string, error),
	) error {
		recoveryCalls++
		if statusCode != http.StatusUnauthorized || problemCode != "api_key_invalid" {
			t.Fatalf("device rejection = HTTP %d / %q", statusCode, problemCode)
		}
		credential, err := provider(ctx)
		providerCalls++
		if err != nil || credential != testAPIKey {
			t.Fatalf("validated recovery credential = %q, %v", credential, err)
		}
		return nil
	}
	opts := bootstrapGlobalOpts(t, srv.URL, runtime)
	account, err := opts.apiClient(testAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = opts.openNativeRegisteredClient(
		context.Background(), account, testAPIKey, &qurlapi.Identity{OwnerID: apitest.MeOwnerID},
	)
	var apiErr *qurlapi.Error
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != "api_key_invalid" {
		t.Fatalf("retried device authorization error = %v, want exact second rejection", err)
	}
	if recoveryCalls != 1 || providerCalls != 1 || len(srv.Requests()) != 2 {
		t.Fatalf("retry loop calls recovery/provider/requests=%d/%d/%d, want 1/1/2",
			recoveryCalls, providerCalls, len(srv.Requests()))
	}
}

func TestOpenNativeRegisteredClient_ExplicitLoginDoesNotRecoverOtherAuthorizationFailures(t *testing.T) {
	tests := []struct {
		name       string
		handler    func(*testing.T) http.HandlerFunc
		wantStatus int
		wantCode   string
	}{
		{
			name:       "unauthorized wrong code",
			handler:    apitest.HandlerAPIKeyExpired401,
			wantStatus: http.StatusUnauthorized,
			wantCode:   "api_key_expired",
		},
		{
			name: "invalid-key code on forbidden status",
			handler: func(t *testing.T) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					apitest.WriteProblem(t, w, http.StatusForbidden, "api_key_invalid", "Forbidden", "not a registered-device invalid-key rejection")
				}
			},
			wantStatus: http.StatusForbidden,
			wantCode:   "api_key_invalid",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			srv.Script(http.MethodGet, "/v1/me", test.handler(t))
			runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: bootstrapRegisteredState(t)}}
			runtime.recoverDeviceAuthorizationFailure = func(context.Context, int, string, func(context.Context) (string, error)) error {
				t.Fatal("non-matching device authorization failure attempted recovery")
				return nil
			}
			opts := bootstrapGlobalOpts(t, srv.URL, runtime)
			account, err := opts.apiClient(testAPIKey)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = opts.openNativeRegisteredClient(
				context.Background(), account, testAPIKey, &qurlapi.Identity{OwnerID: apitest.MeOwnerID},
			)
			var apiErr *qurlapi.Error
			if !errors.As(err, &apiErr) || apiErr.StatusCode != test.wantStatus || apiErr.Code != test.wantCode {
				t.Fatalf("device authorization error = %v, want HTTP %d / %s", err, test.wantStatus, test.wantCode)
			}
			if len(srv.Requests()) != 1 {
				t.Fatalf("device identity requests = %d, want no recovery retry", len(srv.Requests()))
			}
			if !runtime.closed {
				t.Fatal("failed explicit login did not close native runtime")
			}
		})
	}
}

func TestOpenNativeRegisteredClient_WarmDeviceAuthorizationFailureDoesNotReadAccountKey(t *testing.T) {
	srv := apitest.NewServer(t)
	srv.Script(http.MethodGet, "/v1/me", apitest.HandlerAPIKeyInvalid401(t))
	runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: bootstrapRegisteredState(t)}}
	runtime.recoverDeviceAuthorizationFailure = func(context.Context, int, string, func(context.Context) (string, error)) error {
		t.Fatal("ordinary warm open attempted credential recovery")
		return nil
	}
	opts := bootstrapGlobalOpts(t, srv.URL, runtime)
	_, _, err := opts.openNativeRegisteredClient(context.Background(), nil, "", nil)
	var apiErr *qurlapi.Error
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != "api_key_invalid" {
		t.Fatalf("ordinary warm open error = %v, want exact device authorization failure", err)
	}
	if len(srv.Requests()) != 1 {
		t.Fatalf("ordinary warm open requests = %d, want no retry", len(srv.Requests()))
	}
}

func TestOpenNativeRegisteredClient_RefusesRuntimeReplacement(t *testing.T) {
	srv := apitest.NewServer(t)
	existing := &bootstrapNativeRuntime{}
	candidate := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: bootstrapRegisteredState(t)}}
	opts := bootstrapGlobalOpts(t, srv.URL, candidate)
	opts.nativeRuntime = existing
	opened := false
	opts.openNativeRuntime = func(context.Context, connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error) {
		opened = true
		return candidate, nil
	}

	_, _, err := opts.openNativeRegisteredClient(context.Background(), nil, "", nil)
	if err == nil || !strings.Contains(err.Error(), "runtime is already open") {
		t.Fatalf("second registered open error = %v", err)
	}
	if opened {
		t.Fatal("second registered open constructed a replacement runtime")
	}
	if existing.closed || candidate.closed {
		t.Fatalf("refused replacement closed existing/candidate = %t/%t", existing.closed, candidate.closed)
	}
}

func TestOpenNativeRegisteredClient_AccountSwitchHasSafeRecovery(t *testing.T) {
	srv := apitest.NewServer(t)
	state := bootstrapRegisteredState(t)
	runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: state}}
	opts := bootstrapGlobalOpts(t, srv.URL, runtime)
	requested := &qurlapi.Identity{OwnerID: "owner-other-account"}

	_, _, err := opts.openNativeRegisteredClient(context.Background(), nil, "", requested)
	var conflict *deviceAccountConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, auth.ErrDeviceAccountConflict) || errors.Is(err, auth.ErrCredentialConflict) {
		t.Fatalf("account-switch error = %v, want typed credential conflict", err)
	}
	for _, want := range []string{
		apitest.MeKeyID,
		apitest.MeOwnerID,
		requested.OwnerID,
		"qURL dashboard",
		"move or remove the complete state directory",
		"do not edit individual state files",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("account-switch error = %q, want %q", err, want)
		}
	}
	if !runtime.closed {
		t.Fatal("account-switch rejection did not close the native runtime")
	}
}

func TestBindRegisteredDeviceOwnerReportsConcurrentRaceWinner(t *testing.T) {
	registry := &ownerOnlyTestShareRegistry{bindRaceWinnerID: "owner-race-winner"}
	err := bindRegisteredDeviceOwner(
		context.Background(), registry, "/state/connector-v2", "key-device", "owner-requested",
	)
	var conflict *deviceAccountConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, auth.ErrDeviceAccountConflict) || errors.Is(err, auth.ErrCredentialConflict) {
		t.Fatalf("concurrent owner error = %v, want typed credential conflict", err)
	}
	for _, want := range []string{"owner-race-winner", "owner-requested", "key-device", "/state/connector-v2"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("concurrent owner error = %q, want %q", err, want)
		}
	}
}

func TestBindRegisteredDeviceOwnerDoesNotRewriteExistingBinding(t *testing.T) {
	registry := &ownerOnlyTestShareRegistry{ownerID: "owner-existing"}
	if err := bindRegisteredDeviceOwner(
		context.Background(), registry, "/state/connector-v2", "key-device", "owner-existing",
	); err != nil {
		t.Fatal(err)
	}
	if registry.bindCalls != 0 {
		t.Fatalf("warm owner binding called BindOwner %d time(s), want zero", registry.bindCalls)
	}
}

func TestLocalPublishReusesRegisteredIdentityWithoutSecondMeRequest(t *testing.T) {
	srv := apitest.NewServer(t)
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "identity-cache-test"})
	if err != nil {
		t.Fatal(err)
	}
	wantIdentity := &qurlapi.Identity{OwnerID: apitest.MeOwnerID}
	opts := &globalOpts{openRegisteredClient: func(context.Context, qurlapi.AccountClient, string, *qurlapi.Identity) (qurlapi.Client, *qurlapi.Identity, error) {
		return client, wantIdentity, nil
	}}
	registry := &ownerOnlyTestShareRegistry{}
	ownerID, gotClient, err := localPublishOwner(context.Background(), opts, registry, "/state/connector-v2")
	if err != nil {
		t.Fatal(err)
	}
	if ownerID != wantIdentity.OwnerID || gotClient != client || registry.ownerID != wantIdentity.OwnerID {
		t.Fatalf("local publish owner/client/registry = %q/%T/%q", ownerID, gotClient, registry.ownerID)
	}
	if registry.bindCalls != 1 {
		t.Fatalf("local publish bound owner %d time(s), want one", registry.bindCalls)
	}
	if requests := srv.Requests(); len(requests) != 0 {
		t.Fatalf("local publish repeated /v1/me after registered open: %+v", requests)
	}
}

func TestLocalPublishWarmOwnerCachesClientBeforeEnrollment(t *testing.T) {
	srv := apitest.NewServer(t)
	expiresAt := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	srv.Script(http.MethodPost, "/v1/api-keys", func(w http.ResponseWriter, _ *http.Request) {
		apitest.WriteEnvelope(t, w, http.StatusCreated, map[string]any{
			"api_key":    "lv_test_AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8",
			"key_id":     "key_enrollment_warm",
			"kind":       "enrollment_token",
			"target":     "connector",
			"claims":     []map[string]string{{"type": "connector", "id": "warm-local"}},
			"status":     "active",
			"expires_at": expiresAt,
		}, nil)
	})
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "warm-owner-test"})
	if err != nil {
		t.Fatal(err)
	}
	wantIdentity := &qurlapi.Identity{OwnerID: apitest.MeOwnerID}
	opens := 0
	opts := &globalOpts{openRegisteredClient: func(context.Context, qurlapi.AccountClient, string, *qurlapi.Identity) (qurlapi.Client, *qurlapi.Identity, error) {
		opens++
		return client, wantIdentity, nil
	}}
	registry := &ownerOnlyTestShareRegistry{ownerID: wantIdentity.OwnerID}
	ownerID, gotClient, err := localPublishOwner(context.Background(), opts, registry, "/state/connector-v2")
	if err != nil {
		t.Fatal(err)
	}
	if ownerID != wantIdentity.OwnerID || gotClient != client || opens != 1 {
		t.Fatalf("warm owner/client/opens = %q/%T/%d", ownerID, gotClient, opens)
	}
	enrollment := &localEnrollment{opts: opts, target: &publishTarget{}, requestedID: "warm-local"}
	if _, err := enrollment.credential(context.Background(), qurl.AgentEnrollmentCredentialRequest{AgentID: "agent-warm"}); err != nil {
		t.Fatal(err)
	}
	if opens != 1 {
		t.Fatalf("enrollment reopened registered runtime %d time(s), want one total", opens)
	}
	requests := srv.Requests()
	if len(requests) != 1 || requests[0].Method != http.MethodPost || requests[0].Path != "/v1/api-keys" {
		t.Fatalf("warm enrollment requests = %+v, want one token mint and no /v1/me", requests)
	}
}

func TestLocalPublishOwnerRaceReturnsSafeRecovery(t *testing.T) {
	srv := apitest.NewServer(t)
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "owner-race-test"})
	if err != nil {
		t.Fatal(err)
	}
	wantIdentity := &qurlapi.Identity{OwnerID: "owner-requested", Key: &qurlapi.KeyIdentity{KeyID: "key-device"}}
	opts := &globalOpts{openRegisteredClient: func(context.Context, qurlapi.AccountClient, string, *qurlapi.Identity) (qurlapi.Client, *qurlapi.Identity, error) {
		return client, wantIdentity, nil
	}}
	registry := &ownerOnlyTestShareRegistry{bindRaceWinnerID: "owner-race-winner"}
	_, _, err = localPublishOwner(context.Background(), opts, registry, "/state/connector-v2")
	var conflict *deviceAccountConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, auth.ErrDeviceAccountConflict) || errors.Is(err, auth.ErrCredentialConflict) {
		t.Fatalf("local-publish owner race error = %v, want typed credential conflict", err)
	}
	for _, want := range []string{"owner-race-winner", "owner-requested", "key-device", "/state/connector-v2"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("local-publish owner race error = %q, want %q", err, want)
		}
	}
}

func TestWhoamiReusesRegisteredIdentityWithoutSecondMeRequest(t *testing.T) {
	srv := apitest.NewServer(t)
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "whoami-cache-test"})
	if err != nil {
		t.Fatal(err)
	}
	wantIdentity := &qurlapi.Identity{OwnerID: apitest.MeOwnerID}
	var stdout, stderr bytes.Buffer
	root, opts := newRoot("test", &output.Streams{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, func(g *globalOpts) {
		g.openAPIClient = nil
		g.openRegisteredClient = func(context.Context, qurlapi.AccountClient, string, *qurlapi.Identity) (qurlapi.Client, *qurlapi.Identity, error) {
			return client, wantIdentity, nil
		}
	})
	root.SetArgs([]string{"whoami"})
	if code := run(context.Background(), root, opts); code != 0 {
		t.Fatalf("whoami exit = %d, stderr = %q", code, stderr.String())
	}
	if requests := srv.Requests(); len(requests) != 0 {
		t.Fatalf("whoami repeated /v1/me after registered open: %+v", requests)
	}
	if !strings.Contains(stdout.String(), apitest.MeOwnerID) {
		t.Fatalf("whoami stdout = %q, want owner %q", stdout.String(), apitest.MeOwnerID)
	}
	if strings.Contains(stdout.String(), "Device public key:") {
		t.Fatalf("whoami without native device state rendered a device public key:\n%s", stdout.String())
	}
}

// runWhoamiWithStateStore runs whoami as if the native open had succeeded and
// handed off store, and returns the exit code and both streams.
func runWhoamiWithStateStore(t *testing.T, store qurl.AgentStateStore, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	srv := apitest.NewServer(t)
	client, err := qurlapi.New(&qurlapi.Config{BaseURL: srv.URL, APIKey: testAPIKey, Version: "whoami-pubkey-test"})
	if err != nil {
		t.Fatal(err)
	}
	var outBuf, errBuf bytes.Buffer
	root, opts := newRoot("test", &output.Streams{In: strings.NewReader(""), Out: &outBuf, Err: &errBuf}, func(g *globalOpts) {
		g.openAPIClient = nil
		g.openRegisteredClient = func(context.Context, qurlapi.AccountClient, string, *qurlapi.Identity) (qurlapi.Client, *qurlapi.Identity, error) {
			g.nativeStateStore = store
			return client, &qurlapi.Identity{OwnerID: apitest.MeOwnerID, AuthType: "api_key"}, nil
		}
	})
	root.SetArgs(append(args, "whoami"))
	code = run(context.Background(), root, opts)
	return code, outBuf.String(), errBuf.String()
}

// TestWhoamiDevicePublicKeyReadFailureWarns pins that an unreadable or invalid
// device key costs only the key row: whoami still prints the identity, exits 0,
// names the right condition, and never echoes the bad value.
func TestWhoamiDevicePublicKeyReadFailureWarns(t *testing.T) {
	withKey := func(key string) *bootstrapAgentStateStore {
		state := bootstrapRegisteredState(t)
		state.PublicKeyB64 = key
		return &bootstrapAgentStateStore{state: state}
	}
	const unreadable = "could not read the local device public key"
	const invalid = "the local device state has no valid public key"
	const escape = "\x1b[31mRED"
	cases := map[string]struct {
		store *bootstrapAgentStateStore
		want  string
	}{
		"load":                  {&bootstrapAgentStateStore{loadErr: errors.New("state unreadable")}, unreadable},
		"empty public key":      {withKey(""), invalid},
		"not base64":            {withKey(escape), invalid},
		"valid key then escape": {withKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32)) + escape), invalid},
		"wrong length":          {withKey(base64.StdEncoding.EncodeToString([]byte("sixteen byte key"))), invalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := runWhoamiWithStateStore(t, tc.store)
			if code != 0 {
				t.Fatalf("whoami exit = %d, want 0; stderr = %q", code, stderr)
			}
			if !strings.Contains(stdout, apitest.MeOwnerID) || strings.Contains(stdout, "Device public key:") {
				t.Fatalf("whoami stdout = %q, want the owner and no key row", stdout)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("whoami stderr = %q, want %q", stderr, tc.want)
			}
			// The reason is filled in at runtime, so the constant-only jargon
			// gate cannot see it; check the composed warning here.
			if word, found := findForbiddenJargon(stderr); found && name != "load" {
				t.Fatalf("whoami warning %q uses forbidden customer jargon %q", stderr, word)
			}
			if strings.ContainsAny(stdout+stderr, "\x1b\r") || strings.Contains(stderr, "invalid device public key") {
				t.Fatalf("whoami echoed control bytes from local state or repeated itself:\nstdout %q\nstderr %q", stdout, stderr)
			}
		})
	}
}

// TestWhoamiDevicePublicKeyIsReencoded pins that whoami prints a key built
// from the decoded bytes, never the stored string: stray \r or \n (which the
// decoder skips) cannot reach the terminal, and an unpadded key still shows.
func TestWhoamiDevicePublicKeyIsReencoded(t *testing.T) {
	raw := bytes.Repeat([]byte{0x42}, 32)
	canonical := base64.StdEncoding.EncodeToString(raw)
	for name, stored := range map[string]string{
		"carriage return": canonical[:10] + "\r" + canonical[10:],
		"line feed":       canonical[:10] + "\n" + canonical[10:],
		"unpadded":        base64.RawStdEncoding.EncodeToString(raw),
	} {
		t.Run(name, func(t *testing.T) {
			state := bootstrapRegisteredState(t)
			state.PublicKeyB64 = stored
			code, stdout, stderr := runWhoamiWithStateStore(t, &bootstrapAgentStateStore{state: state})
			if code != 0 || stderr != "" {
				t.Fatalf("whoami = %d, stderr %q; want success with no warning", code, stderr)
			}
			if !strings.Contains(stdout, "Device public key:  "+canonical+"\n") || strings.Contains(stdout, "\r") {
				t.Fatalf("whoami stdout = %q, want the canonical key %q and no stray control bytes", stdout, canonical)
			}
		})
	}
}

// TestWhoamiDevicePublicKeyNilState pins the empty-state guard: no state means
// no key row and no warning.
func TestWhoamiDevicePublicKeyNilState(t *testing.T) {
	code, stdout, stderr := runWhoamiWithStateStore(t, &bootstrapAgentStateStore{})
	if code != 0 || strings.Contains(stdout, "Device public key:") || stderr != "" {
		t.Fatalf("whoami = %d, stdout %q, stderr %q; want success with no key row and no warning", code, stdout, stderr)
	}
}

// TestWhoamiQuietSkipsDevicePublicKeyRead pins that plain --quiet, which
// prints only the owner id, never touches device state.
func TestWhoamiQuietSkipsDevicePublicKeyRead(t *testing.T) {
	store := &bootstrapAgentStateStore{loadErr: errors.New("quiet whoami must not read state")}
	code, stdout, stderr := runWhoamiWithStateStore(t, store, "-q")
	if code != 0 || stdout != apitest.MeOwnerID+"\n" || stderr != "" {
		t.Fatalf("whoami -q = %d, stdout %q, stderr %q; want the bare owner id and no state read", code, stdout, stderr)
	}
}

// TestWhoamiJSONQuietStillShowsDevicePublicKey pins the other half of the
// quiet gate: JSON wins over --quiet in the printer, so it still reads the key.
func TestWhoamiJSONQuietStillShowsDevicePublicKey(t *testing.T) {
	state := bootstrapRegisteredState(t)
	code, stdout, stderr := runWhoamiWithStateStore(t, &bootstrapAgentStateStore{state: state}, "-o", "json", "-q")
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"device_public_key_b64": "`+state.PublicKeyB64+`"`) {
		t.Fatalf("whoami -o json -q = %d, stdout %q, stderr %q; want the device public key", code, stdout, stderr)
	}
}

// TestWhoamiShowsNativeDevicePublicKey pins that whoami reads the public key
// from the handed-off agent state store and renders it.
func TestWhoamiShowsNativeDevicePublicKey(t *testing.T) {
	state := bootstrapRegisteredState(t)
	code, stdout, stderr := runWhoamiWithStateStore(t, &bootstrapAgentStateStore{state: state}, "-o", "json")
	if code != 0 {
		t.Fatalf("whoami exit = %d, stderr = %q", code, stderr)
	}
	var doc struct {
		DevicePublicKeyB64 string `json:"device_public_key_b64"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode whoami JSON %q: %v", stdout, err)
	}
	if doc.DevicePublicKeyB64 != state.PublicKeyB64 {
		t.Fatalf("device_public_key_b64 = %q, want the persisted %q", doc.DevicePublicKeyB64, state.PublicKeyB64)
	}
	if strings.Contains(stdout, state.PrivateKeyB64) || strings.Contains(stdout, state.DeviceAPIKey) {
		t.Fatalf("whoami leaked device secret material:\n%s", stdout)
	}
}

func TestRunKeepsCompletedCommandSuccessfulWhenNativeRuntimeCloseFails(t *testing.T) {
	var stdout, stderr bytes.Buffer
	streams := &output.Streams{In: strings.NewReader(""), Out: &stdout, Err: &stderr}
	root, opts := newRoot("close-test", streams)
	runtime := &bootstrapNativeRuntime{closeErr: errors.New("close failure")}
	opts.nativeRuntime = runtime
	root.SetArgs([]string{"help"})
	if code := run(context.Background(), root, opts); code != 0 {
		t.Fatalf("completed help exit = %d, stderr = %q", code, stderr.String())
	}
	if !runtime.closed || !strings.Contains(stderr.String(), "local native-state cleanup reported a problem") {
		t.Fatalf("runtime closed=%t stderr=%q", runtime.closed, stderr.String())
	}
}

func TestRunRendersCommandErrorBeforeNativeRuntimeCloseWarning(t *testing.T) {
	var stdout, stderr bytes.Buffer
	streams := &output.Streams{In: strings.NewReader(""), Out: &stdout, Err: &stderr}
	root, opts := newRoot("close-test", streams)
	opts.nativeRuntime = &bootstrapNativeRuntime{closeErr: errors.New("close failure")}
	root.SetArgs([]string{"not-a-command"})
	if code := run(context.Background(), root, opts); code == 0 {
		t.Fatalf("invalid command exit = %d, stderr = %q", code, stderr.String())
	}
	commandError := strings.Index(stderr.String(), "unknown command")
	cleanupWarning := strings.Index(stderr.String(), "local native-state cleanup reported a problem")
	if commandError < 0 || cleanupWarning <= commandError {
		t.Fatalf("command error/cleanup warning order = %d/%d in %q", commandError, cleanupWarning, stderr.String())
	}
}

func TestPublishDefaultsToDeviceEnrollment(t *testing.T) {
	for _, tc := range []struct {
		name, supervision string
		quiet             bool
		want              int
	}{
		{"native", "native", false, 0}, {"quiet", "native", true, 0}, {"supervised", "external", false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := apitest.NewServer(t)
			state := bootstrapRegisteredState(t)
			runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: state}}
			var stdout, stderr bytes.Buffer
			called := false
			stateDir := connectorStateTestDir(t)
			registry := &ownerOnlyTestShareRegistry{}
			root, opts := newRoot("test", &output.Streams{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, func(g *globalOpts) {
				g.lookupEnv = func(string) (string, bool) { return "", false }
				g.configDir = t.TempDir()
				g.resolveShareStateDir = func(string) (string, error) { return stateDir, nil }
				g.resolveHubBootstrap = func() (qurl.HubBootstrap, error) { return qurl.HubBootstrap{}, nil }
				g.openShareRegistry = func(string) (localShareRegistry, error) { return registry, nil }
				g.openNativeRuntime = func(ctx context.Context, cfg connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error) {
					called = true
					request := qurl.AgentEnrollmentCredentialRequest{AgentID: state.AgentID, PublicKeyB64: state.PublicKeyB64}
					got, err := cfg.EnrollmentCredentialProvider(ctx, request)
					want, _ := qurl.AnonymousEnrollmentCredential(ctx, request)
					if err != nil || got != want {
						t.Fatalf("anonymous enrollment = %q, %v", got, err)
					}
					if _, err := cfg.EnrollmentCredentialProvider(ctx, request); err != nil {
						t.Fatal(err)
					}
					return runtime, nil
				}
			})
			args := []string{"publish", "https://example.test", "--name", "Example", "--endpoint", srv.URL, "--supervision", tc.supervision}
			if tc.quiet {
				args = append(args, "--quiet")
			}
			root.SetArgs(args)
			if code := run(context.Background(), root, opts); code != tc.want {
				t.Fatalf("exit=%d want=%d stderr=%s", code, tc.want, stderr.String())
			}
			if called != (tc.want == 0) {
				t.Fatalf("runtime called=%v", called)
			}
			if tc.want == 0 {
				if !strings.Contains(stdout.String(), srv.Key.CRID) {
					t.Fatalf("missing published CRID: %s", stdout.String())
				}
				if strings.Contains(stderr.String(), "Using a new device identity") == tc.quiet {
					t.Fatalf("notice quiet=%v stderr=%s", tc.quiet, stderr.String())
				}
				if strings.Count(stderr.String(), "Using a new device identity") > 1 {
					t.Fatal("enrollment retry repeated the device notice")
				}
				for _, request := range srv.Requests() {
					if request.Path == "/v1/api-keys" {
						t.Fatal("anonymous publication tried to mint an account enrollment token")
					}
				}
			}
		})
	}
}

// Even read commands open a runtime that can refresh durable enrollment state.
// They must use the namespace's declared supervision mode before that open.
func TestRegisteredOpenHonorsExternalNamespace(t *testing.T) {
	for _, mode := range []connectorstate.RuntimeSupervision{connectorstate.RuntimeSupervisionNative, connectorstate.RuntimeSupervisionExternal} {
		t.Run(string(mode), func(t *testing.T) {
			srv := apitest.NewServer(t)
			runtime := &bootstrapNativeRuntime{store: &bootstrapAgentStateStore{state: bootstrapRegisteredState(t)}}
			opts := bootstrapGlobalOpts(t, srv.URL, runtime)
			stateDir, err := opts.resolveShareStateDir("")
			if err != nil {
				t.Fatal(err)
			}
			if err := connectorstate.EstablishExternalRuntimeMode(context.Background(), stateDir); err != nil {
				t.Fatal(err)
			}
			opts.resolvedSupervision = mode
			opts.openRegisteredClient = opts.openNativeRegisteredClient
			defer func() { _ = opts.closeAPIClient() }()
			if mode == connectorstate.RuntimeSupervisionNative {
				opts.openNativeRuntime = func(context.Context, connectorshare.NativeRuntimeConfig) (registeredNativeRuntime, error) {
					t.Error("mismatched supervision opened durable runtime")
					return nil, errors.New("unexpected runtime open")
				}
			}
			_, err = opts.newClient(context.Background())
			if mode == connectorstate.RuntimeSupervisionNative {
				if !errors.Is(err, connectorstate.ErrRuntimeSupervision) || !strings.Contains(err.Error(), "--supervision external") {
					t.Fatalf("wrong supervision remedy: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBindRegisteredDeviceOwnerPreservesDeviceOwnedNamespace(t *testing.T) {
	registry := &ownerOnlyTestShareRegistry{ownerID: "device:existing-guest"}
	err := bindRegisteredDeviceOwner(context.Background(), registry, "/state/guest", "key-existing", "auth0|signed-in-account")
	if !errors.Is(err, auth.ErrDeviceAccountConflict) || registry.bindCalls != 0 || registry.ownerID != "device:existing-guest" {
		t.Fatalf("account authority changed device-owned namespace: error=%v binds=%d owner=%q", err, registry.bindCalls, registry.ownerID)
	}
}
