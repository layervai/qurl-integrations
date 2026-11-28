package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/layervai/qurl-integrations/apps/cli/internal/accessrules"
	"github.com/layervai/qurl-integrations/apps/cli/internal/apitest"
)

func TestConsumerConfigurePasskeyRequirement(t *testing.T) {
	for _, required := range []bool{true, false} {
		t.Run(map[bool]string{true: "required", false: "optional"}[required], func(t *testing.T) {
			srv := apitest.NewServer(t)
			requests := 0
			srv.Script(http.MethodPatch, "/v1/resources/"+srv.Key.CRID, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Policy map[string]any `json:"consumer_access"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				got, _ := body.Policy["require_passkey"].(bool)
				if got != required {
					t.Fatalf("require_passkey=%v", body.Policy)
				}
				requests++
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID, "private": true, "type": "url", "status": "active", "consumer_access": body.Policy}, nil)
			})
			flag := "--require-passkey"
			if !required {
				flag += "=false"
			}
			result := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "access", "configure", srv.Key.CRID, "--mode", "review", "--version", "0", flag, "-o", "json"}})
			if result.code != 0 || requests != 1 {
				t.Fatalf("exit=%d requests=%d error=%s", result.code, requests, result.stderr.String())
			}
			if strings.Contains(result.stdout.String(), `"require_passkey": true`) != required {
				t.Fatalf("output lost requirement: %s", result.stdout.String())
			}
		})
	}
}

func TestPublishPasskeyRequirement(t *testing.T) {
	srv := apitest.NewServer(t)
	requests := 0
	srv.Script(http.MethodPost, "/v1/resources", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		policy, ok := body["consumer_access"].(map[string]any)
		if !ok || policy["require_passkey"] != true {
			t.Fatalf("policy did not require passkey: %v", body)
		}
		requests++
		apitest.WriteEnvelope(t, w, http.StatusCreated, map[string]any{"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID, "private": true, "type": "url", "status": "active", "consumer_access": policy, "found_existing": false, "resource_url": "https://qurl.link/" + srv.Key.CRID, "target_url": "https://example.com/test"}, nil)
	})
	result := runCLI(t, &runOpts{args: []string{"--endpoint", srv.URL, "publish", "https://example.com/test", "--name", "Team app", "--access", "review", "--require-passkey", "-o", "json"}})
	if result.code != 0 || requests != 1 {
		t.Fatalf("exit=%d requests=%d error=%s", result.code, requests, result.stderr.String())
	}
}

func TestRulesKeepExplicitPasskeyChoice(t *testing.T) {
	for _, flag := range []string{"--require-passkey", "--require-passkey=false"} {
		result := runCLI(t, &runOpts{args: []string{"rules", "create", "Team", "--mode", "review", flag, "-o", "json"}, env: map[string]string{}, shareStateDir: connectorStateTestDir(t)})
		var rule accessrules.Definition
		if result.code != 0 || json.Unmarshal(result.stdout.Bytes(), &rule) != nil || rule.RequirePasskey == nil || *rule.RequirePasskey != (flag == "--require-passkey") {
			t.Fatalf("%s: exit %d %s %s", flag, result.code, result.stdout.String(), result.stderr.String())
		}
		if rule.Policy(1).RequirePasskey != *rule.RequirePasskey {
			t.Fatal("saved rule lost credential requirement")
		}
	}
	for _, args := range [][]string{
		{"rules", "create", "Bad", "--mode", "public", "--require-passkey"},
		{"publish", "https://example.com", "--access", "keys", "--require-passkey"},
		{"publish", "https://example.com", "--require-passkey=false"},
		{"access", "configure", "invalid", "--mode", "keys", "--require-passkey=false"},
	} {
		result := runCLI(t, &runOpts{args: args, env: map[string]string{}, shareStateDir: connectorStateTestDir(t)})
		if result.code != 2 || !strings.Contains(result.stderr.String(), "--require-passkey") {
			t.Fatalf("%v: exit %d %s", args, result.code, result.stderr.String())
		}
	}
}

func TestConsumerConfigureKeepsExistingPasskeyRequirement(t *testing.T) {
	for _, flag := range []string{"", "--require-passkey=false"} {
		t.Run(flag, func(t *testing.T) {
			srv := apitest.NewServer(t)
			path := "/v1/resources/" + srv.Key.CRID
			reads, writes := 0, 0
			srv.Script(http.MethodGet, path, func(w http.ResponseWriter, _ *http.Request) {
				reads++
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource": map[string]any{
					"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID, "private": true, "type": "url", "status": "active",
					"consumer_access_version": 3, "consumer_access": map[string]any{"mode": "review", "version": 3, "require_passkey": true},
				}}, nil)
			})
			srv.Script(http.MethodPatch, path, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Policy map[string]any `json:"consumer_access"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				required, _ := body.Policy["require_passkey"].(bool)
				if required != (flag == "") {
					t.Fatalf("passkey setting changed: %v", body.Policy)
				}
				writes++
				apitest.WriteEnvelope(t, w, http.StatusOK, map[string]any{"resource_id": srv.Key.ResourceID, "crid": srv.Key.CRID, "private": true, "type": "url", "status": "active", "consumer_access": body.Policy}, nil)
			})
			args := []string{"--endpoint", srv.URL, "access", "configure", srv.Key.CRID, "--mode", "review", "--version", "3", "-o", "json"}
			if flag != "" {
				args = append(args, flag)
			}
			result := runCLI(t, &runOpts{args: args})
			wantReads := 0
			if flag == "" {
				wantReads = 1
			}
			if result.code != 0 || writes != 1 || reads != wantReads {
				t.Fatalf("exit=%d reads=%d writes=%d error=%s", result.code, reads, writes, result.stderr.String())
			}
		})
	}
}
