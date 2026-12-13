package internal

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/layervai/qurl-integrations/apps/slack/internal/slackdata"
	"github.com/layervai/qurl-integrations/apps/slack/internal/testddb"
)

type revokePolicyBoundaryDDB struct {
	*dynamodb.Client
	before func(int)
	calls  int
}

func (d *revokePolicyBoundaryDDB) TransactWriteItems(ctx context.Context, in *dynamodb.TransactWriteItemsInput, opts ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error) {
	d.calls++
	d.before(d.calls)
	return d.Client.TransactWriteItems(ctx, in, opts...)
}

func TestPolicyRevokeHandlerDynamoDBLocal(t *testing.T) {
	for _, mode := range []string{"one rebind", "two rebinds", "binding removed", "resource not found", "resource gone"} {
		t.Run(mode, func(t *testing.T) {
			client, workspace, policies := testddb.New(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			store, err := slackdata.NewStore(ctx, slackdata.WithDynamoDBClient(client), slackdata.WithTableNames(workspace, policies))
			if err != nil {
				t.Fatal(err)
			}
			const team, channel = "TRETRY001", "CRETRY001"
			if err := bindHandlerPolicyAdmin(ctx, store, &slackdata.WorkspaceMapping{TeamID: team, OwnerID: testAdminOwnerID}, testAdminOwnerID); err != nil {
				t.Fatal(err)
			}
			actor, err := store.AuthorizePolicyWrite(ctx, team, testAdminOwnerID)
			if err != nil {
				t.Fatal(err)
			}
			ctx = actor.Context(ctx)
			for _, alias := range []string{"reuse", "second"} {
				if err := store.BindChannelAlias(ctx, team, channel, alias, "r_dead"); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.ExposeResourceToChannel(ctx, team, channel, "r_dead"); err != nil {
				t.Fatal(err)
			}
			db := &revokePolicyBoundaryDDB{Client: client}
			db.before = func(attempt int) {
				if mode == "binding removed" || strings.HasPrefix(mode, "resource ") {
					if err := store.DeleteWorkspaceMapping(ctx, team); err != nil {
						t.Fatal(err)
					}
					return
				}
				if attempt > 1 && mode != "two rebinds" {
					return
				}
				alias := "reuse"
				if attempt == 2 {
					alias = "second"
				}
				_, err := client.UpdateItem(ctx, &dynamodb.UpdateItemInput{TableName: aws.String(policies), Key: map[string]ddbtypes.AttributeValue{"slack_team_id": &ddbtypes.AttributeValueMemberS{Value: team}, "slack_channel_id": &ddbtypes.AttributeValueMemberS{Value: channel}}, UpdateExpression: aws.String("SET alias_bindings.#alias = :live"), ExpressionAttributeNames: map[string]string{"#alias": alias}, ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":live": &ddbtypes.AttributeValueMemberS{Value: "r_live"}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			store.Client = db
			deletes := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testResourcesPath+"/r_dead" {
					http.NotFound(w, r)
					return
				}
				if r.Method == http.MethodGet {
					if strings.HasPrefix(mode, "resource ") {
						status := http.StatusNotFound
						if mode == "resource gone" {
							status = http.StatusGone
						}
						w.WriteHeader(status)
						_, _ = w.Write([]byte(revokeNotFoundBody))
						return
					}
					respondQURLEnvelope(t, w, map[string]any{"resource": map[string]any{testKeyResourceID: "r_dead", testKeyType: "url", testKeyStatus: "active"}})
					return
				}
				if r.Method == http.MethodDelete {
					deletes++
					w.WriteHeader(http.StatusNoContent)
					return
				}
				http.NotFound(w, r)
			}))
			defer upstream.Close()
			h := newTestHandler(t, upstream)
			h.cfg.AdminStore = store
			h.cfg.AuthProvider = &recordingAuthProvider{apiKey: "local-test-key"}
			reply := h.revokeResource(ctx, slog.Default(), team, testAdminOwnerID, "r_dead", "dead")
			wantDeletes, wantReply := 1, "Revoked"
			if strings.HasPrefix(mode, "resource ") {
				wantDeletes, wantReply = 0, "not found"
			}
			if deletes != wantDeletes || !strings.Contains(reply, wantReply) {
				t.Fatalf("upstream revoke not completed: %q", reply)
			}
			if strings.Contains(reply, "Channel bindings may remain") != (mode != "one rebind") {
				t.Fatalf("cleanup residue was misreported: %q", reply)
			}
			wantCalls := 2
			if mode == "binding removed" || strings.HasPrefix(mode, "resource ") {
				wantCalls = 1
			}
			if db.calls != wantCalls {
				t.Fatalf("attempts=%d want=%d", db.calls, wantCalls)
			}
			allowed := physicalPolicyResources(ctx, t, client, policies, team, channel)
			_, dead := allowed["r_dead"]
			if dead != (mode != "one rebind") {
				t.Fatalf("dead grant retained=%v", dead)
			}
			if mode != "binding removed" && !strings.HasPrefix(mode, "resource ") {
				if _, live := allowed["r_live"]; !live {
					t.Fatal("live rebound alias lost")
				}
			}
		})
	}
}
