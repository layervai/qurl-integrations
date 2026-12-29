package qurlapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/layervai/qurl-go/crid"
	"github.com/layervai/qurl-go/qurl"
)

// PublicSignInCRID looks up a published entrance at the configured API only.
// The named origin receives no request. An unmapped name returns an empty ID.
func PublicSignInCRID(ctx context.Context, endpoint, host string) (string, error) {
	if err := validateAccountEndpoint(endpoint); err != nil {
		return "", err
	}
	base, err := url.Parse(endpoint)
	if err != nil || base.User != nil || base.RawQuery != "" || base.Fragment != "" || !ValidDomain(host) {
		return "", errors.New("invalid sign-in lookup")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/v1/access-entrances/"+host, nil)
	if err != nil {
		return "", err
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("cannot look up the sign-in domain right now")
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
