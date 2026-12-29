package qurlapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/layervai/qurl-go/crid"
	"github.com/layervai/qurl-go/qurl"
)

// PublicSignInCRID looks up a published entrance at the configured API only.
// The named origin receives no request. An unmapped name returns an empty ID.
// TODO(upstream-contract): qurl-service#2351 returns a bare crid on success and 404 for no mapping.
func PublicSignInCRID(ctx context.Context, cfg *Config, host string) (string, error) {
	endpoint := cfg.BaseURL
	if err := validateAccountEndpoint(endpoint); err != nil {
		return "", err
	}
	base, err := url.Parse(endpoint)
	if err != nil || base.User != nil || base.RawQuery != "" || base.Fragment != "" || !ValidDomain(host) {
		return "", errors.New("invalid sign-in lookup")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/v1/access-entrances/"+host, http.NoBody)
	if err != nil {
		return "", err
	}
	public := *cfg
	public.APIKey, public.OwnerID = "", ""
	client := newTransport(&public)
	client.next.Jar = nil
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", qurl.ErrCRIDLinkUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return "", nil
	case http.StatusTooManyRequests:
		return "", qurl.ErrCRIDLinkRateLimited
	default:
		return "", qurl.ErrCRIDLinkUnavailable
	}
	var result struct {
		CRID string `json:"crid"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1025))
	if err != nil || len(body) > 1024 || json.Unmarshal(body, &result) != nil {
		return "", qurl.ErrInvalidAPIResponse
	}
	if _, err := crid.Parse(result.CRID); err != nil {
		return "", qurl.ErrInvalidAPIResponse
	}
	return result.CRID, nil
}
