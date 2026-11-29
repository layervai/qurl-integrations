package qurlapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/layervai/qurl-go/qurl"
)

// Identity is the repo-owned result of Me: who the configured credential is,
// as echoed by the platform. It carries authentication identity, not plan or
// usage data. Linked devices also receive the verified account email.
type Identity struct {
	// OwnerID identifies the resource owner, including device namespaces.
	OwnerID string
	// AccountID is the linked browser account, when echoed by the service.
	// TODO(upstream-contract): qurl-service /v1/me returns optional account_id
	// and account_email (qurl-service#2217); keep both separate for scripts.
	AccountID string
	// AccountEmail is the linked account email, when returned by the service.
	AccountEmail string
	// AuthType is how the request authenticated ("api_key" for CLI keys).
	AuthType string
	// Key identifies the API key itself; nil when the platform omitted the
	// block (non-key authentication).
	Key *KeyIdentity
}

// KeyIdentity is the non-secret identity of an API key.
type KeyIdentity struct {
	KeyID string
	// Kind is the credential kind ("api_key" for durable customer keys).
	// Unknown future values pass through untouched.
	Kind string
	// Scopes come back in alphabetical order (a platform contract).
	Scopes []string
	// ExpiresAt is nil for non-expiring keys.
	ExpiresAt *time.Time
}

// TODO(upstream-contract): meData mirrors GET /v1/me. Like Discord's identity
// reader, it requires nonblank owner_id and treats display fields as optional.
// This general reader also accepts JWT identities without api_key; Discord's
// saved-key reader requires that block because it authenticates with an API key.
type meData struct {
	OwnerID      string `json:"owner_id"`
	AccountID    string `json:"account_id"`
	AccountEmail string `json:"account_email"`
	AuthType     string `json:"auth_type"`
	APIKey       *struct {
		KeyID     string     `json:"key_id"`
		Kind      string     `json:"kind"`
		Scopes    []string   `json:"scopes"`
		ExpiresAt *time.Time `json:"expires_at"`
	} `json:"api_key"`
}

// Me asks the platform who the configured credential is (GET /v1/me). Login
// uses it to validate a key before storing anything; whoami renders it.
func (c *client) Me(ctx context.Context) (*Identity, error) {
	reply, err := c.doREST(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil {
		return nil, err
	}
	if reply.status != http.StatusOK {
		return nil, reply.problem()
	}
	var env struct {
		Data meData `json:"data"`
	}
	if err := json.Unmarshal(reply.body, &env); err != nil {
		return nil, fmt.Errorf("%w: decode identity response: %w", qurl.ErrInvalidAPIResponse, err)
	}
	if strings.TrimSpace(env.Data.OwnerID) == "" {
		return nil, fmt.Errorf("%w: identity response missing owner_id", qurl.ErrInvalidAPIResponse)
	}
	id := &Identity{OwnerID: env.Data.OwnerID, AccountID: env.Data.AccountID, AccountEmail: env.Data.AccountEmail, AuthType: env.Data.AuthType}
	if k := env.Data.APIKey; k != nil {
		id.Key = &KeyIdentity{
			KeyID:     k.KeyID,
			Kind:      k.Kind,
			Scopes:    k.Scopes,
			ExpiresAt: k.ExpiresAt,
		}
	}
	return id, nil
}
