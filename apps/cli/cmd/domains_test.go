package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/layervai/qurl-integrations/apps/cli/internal/apitest"
)

func TestDomains(t *testing.T) {
	key := apitest.FixedResourceKey(t)
	id := key.CRID
	const name = "app.example.com"
	const get = "GET /v1/domains/app.example.com?check_access_entrance=true"
	const verify = "POST /v1/domains/app.example.com/verify"
	const domain = `{"data":{"domain":"app.example.com","status":"active","dns_records":[{"type":"TXT","name":"app.example.com","value":"proof"}]}}`
	sign := func(host string) string {
		return fmt.Sprintf(`{"data":{"domain":"app.example.com","status":"active","access_entrance":{"hostname":%q,"resource_crid":%q,"page_ready":false}}}`, host, id)
	}
	type step struct{ request, body, reply string }
	patch := "PATCH /v1/resources/" + id
	for _, tc := range []struct {
		name  string
		args  []string
		steps []step
		want  string
		fail  bool
	}{
		{"empty", []string{"list", "-o", "json"}, []step{{"GET /v1/domains", "", `{"meta":{"page_size":20,"has_more":false}}`}}, `"domains": []`, false},
		{"cursor", []string{"list", "--cursor", "a+b", "--quiet"}, []step{{"GET /v1/domains?cursor=a%2Bb", "", `{"data":[{"domain":"app.example.com","status":"active"}],"meta":{"has_more":false}}`}}, name, false},
		{"register", []string{"add", "APP.example.com"}, []step{{"POST /v1/domains", `{"domain":"app.example.com"}`, domain}}, "proof", false},
		{"status", []string{"get", name}, []step{{get, "", domain}}, "active", false},
		{"verify", []string{"verify", name}, []step{{verify, "", domain}, {get, "", domain}}, "active", false},
		{"map", []string{"map", name, id, "-o", "json"}, []step{{patch, `{"custom_domain":"app.example.com"}`, fmt.Sprintf(`{"data":{"resource_id":%q,"crid":%q,"custom_domain":"app.example.com"}}`, key.ResourceID, id)}}, name, false},
		{"unmap", []string{"unmap", id}, []step{{patch, `{"custom_domain":""}`, fmt.Sprintf(`{"data":{"resource_id":%q,"crid":%q}}`, key.ResourceID, id)}}, "unmapped", false},
		{"wrong key", []string{"map", name, id}, []step{{patch, `{"custom_domain":"app.example.com"}`, fmt.Sprintf(`{"data":{"resource_id":%q,"crid":%q,"custom_domain":"app.example.com"}}`, apitest.GenerateResourceKey(t).ResourceID, id)}}, "", true},
		{"default hostname", []string{"sign-in", name, id}, []step{{verify + "?access_resource=" + id, "", domain}, {get, "", sign("access." + name)}}, "access." + name, false},
		{"wrong resource", []string{"map", name, id}, []step{{patch, `{"custom_domain":"app.example.com"}`, `{"data":{"crid":"other","custom_domain":"app.example.com"}}`}}, "", true},
		{"apex", []string{"sign-in", name, id, "--prefix", "@"}, []step{{verify + "?access_prefix=%40&access_resource=" + id, "", domain}, {get, "", sign(name)}}, id, false},
		{"prefix", []string{"sign-in", name, id, "--prefix", "login"}, []step{{verify + "?access_prefix=login&access_resource=" + id, "", domain}, {get, "", sign("login." + name)}}, "login." + name, false},
		{"wrong hostname", []string{"sign-in", name, id, "--prefix", "@"}, []step{{verify + "?access_prefix=%40&access_resource=" + id, "", domain}, {get, "", sign("login." + name)}}, "", true},
		{"bad prefix", []string{"sign-in", name, id, "--prefix", "login.bad"}, nil, "", true},
		{"bad hostname", []string{"map", "../me", id}, nil, "", true},
		{"bad id", []string{"map", name, "bad"}, nil, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := tc.steps
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testAPIKey {
					t.Error("missing account credential")
				}
				if len(steps) == 0 {
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(400)
					return
				}
				expected := steps[0]
				steps = steps[1:]
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Method+" "+r.RequestURI != expected.request || string(body) != expected.body {
					t.Errorf("unexpected request %s %s %s: %v", r.Method, r.RequestURI, body, err)
				}
				w.Header().Set("Content-Type", "application/json")
				if expected.request == "POST /v1/domains" {
					w.WriteHeader(http.StatusCreated)
				}
				_, _ = io.WriteString(w, expected.reply)
			}))
			res := runCLI(t, &runOpts{args: append([]string{"--endpoint", srv.URL, "domains"}, tc.args...)})
			srv.Close()
			out := res.stdout.String()
			if len(steps) != 0 || (res.code != 0) != tc.fail || !strings.Contains(out, tc.want) || (tc.fail && out != "") {
				t.Fatalf("remaining %d exit %d out %q err %q", len(steps), res.code, out, res.stderr.String())
			}
			if strings.Contains(out+res.stderr.String(), testAPIKey) {
				t.Fatal("credential in output")
			}
			if strings.Contains(strings.Join(tc.args, " "), "json") && !json.Valid(res.stdout.Bytes()) {
				t.Error("invalid JSON")
			}
		})
	}
}

func TestDomainsRequiresAccountKey(t *testing.T) {
	res := runCLI(t, &runOpts{args: []string{"domains", "list"}, env: map[string]string{}})
	if res.code == 0 || !strings.Contains(res.stderr.String(), "QURL_API_KEY") {
		t.Fatalf("exit %d: %s", res.code, res.stderr.String())
	}
}
