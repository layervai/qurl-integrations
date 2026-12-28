package qurlapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/layervai/qurl-go/qurl"
)

// Domains uses account authority. Registered devices cannot manage domains.
type Domains struct{ c *client }

// NewDomains opens the account client without enrolling a device.
func NewDomains(cfg *Config) (*Domains, error) {
	c, err := newAccountClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Domains{c: c}, nil
}

// DNSRecord is one required DNS entry and its verification state.
type DNSRecord struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	Verified bool   `json:"verified"`
}

type recordCheck struct {
	Verified bool   `json:"verified"`
	Error    string `json:"error,omitempty"`
}
type domainChecks struct {
	TXT     recordCheck `json:"txt"`
	ACME    recordCheck `json:"acme_cname"`
	Routing recordCheck `json:"traffic_routing"`
}

// Domain reports registration and optional sign-in configuration.
type Domain struct {
	Checks   *domainChecks `json:"checks,omitempty"`
	Domain   string        `json:"domain"`
	Status   string        `json:"status"`
	Ready    bool          `json:"ready_for_qurls"`
	Records  []DNSRecord   `json:"dns_records,omitempty"`
	Entrance *struct {
		Checks    *domainChecks `json:"checks,omitempty"`
		Hostname  string        `json:"hostname"`
		Status    string        `json:"status"`
		CRID      string        `json:"resource_crid,omitempty"`
		Editable  bool          `json:"prefix_editable"`
		Ready     bool          `json:"page_ready"`
		Records   []DNSRecord   `json:"dns_records,omitempty"`
		Resources []struct {
			CRID string `json:"crid"`
			Apex bool   `json:"supports_apex"`
		} `json:"resources,omitempty"`
	} `json:"access_entrance,omitempty"`
}

// DomainPage carries a page of registrations and its continuation cursor.
type DomainPage struct {
	Domains []Domain `json:"domains"`
	Cursor  string   `json:"next_cursor,omitempty"`
}

// DomainMapping identifies the resource and its saved custom domain.
type DomainMapping struct {
	CRID   string `json:"crid"`
	Domain string `json:"custom_domain"`
}

var domainLabel = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

// ValidDomain checks a lowercase ASCII hostname before use in an API path.
func ValidDomain(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// TODO(upstream-contract): SuccessList omits empty data but always sends has_more.
// Get includes eligible sign-in resources only with check_access_entrance.
// Verify selects the exact eligible CRID and returns parent DNS checks only.
const domainsPath = "/v1/domains"

// List returns one page, including an empty page when the service omits data.
func (d *Domains) List(ctx context.Context, cursor string) (*DomainPage, error) {
	path := domainsPath
	if cursor != "" {
		path += "?cursor=" + url.QueryEscape(cursor)
	}
	reply, err := d.c.doREST(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if reply.status != http.StatusOK {
		return nil, reply.problem()
	}
	var env struct {
		Data []Domain `json:"data"`
		Meta struct {
			More   *bool  `json:"has_more"`
			Cursor string `json:"next_cursor"`
		} `json:"meta"`
	}
	if json.Unmarshal(reply.body, &env) != nil || env.Meta.More == nil || *env.Meta.More != (env.Meta.Cursor != "") {
		return nil, fmt.Errorf("%w: invalid domain page", qurl.ErrInvalidAPIResponse)
	}
	if env.Data == nil {
		env.Data = []Domain{}
	}
	for i, item := range env.Data {
		// Only show DNS proof values for a specifically requested domain.
		env.Data[i].Records = nil
		env.Data[i].Entrance = nil
		if !ValidDomain(item.Domain) || item.Status == "" {
			return nil, fmt.Errorf("%w: invalid domain entry", qurl.ErrInvalidAPIResponse)
		}
	}
	return &DomainPage{Domains: env.Data, Cursor: env.Meta.Cursor}, nil
}

// Get requests fresh sign-in checks and eligible resources.
func (d *Domains) Get(ctx context.Context, name string) (*Domain, error) {
	reply, err := d.c.doREST(ctx, http.MethodGet, domainsPath+"/"+url.PathEscape(name)+"?check_access_entrance=true", nil)
	return domainResponse(reply, err, name, http.StatusOK)
}

// Add registers a domain once and returns its DNS instructions.
func (d *Domains) Add(ctx context.Context, name string) (*Domain, error) {
	reply, err := d.c.doRESTOnce(ctx, http.MethodPost, domainsPath, map[string]string{"domain": name})
	return domainResponse(reply, err, name, http.StatusCreated)
}

// Verify checks DNS and optionally selects a sign-in destination.
func (d *Domains) Verify(ctx context.Context, name, id, prefix string) (*Domain, error) {
	path := domainsPath + "/" + url.PathEscape(name) + "/verify"
	if id != "" {
		q := url.Values{"access_resource": {id}}
		if prefix != "" {
			q.Set("access_prefix", prefix)
		}
		path += "?" + q.Encode()
	}
	reply, err := d.c.doRESTOnce(ctx, http.MethodPost, path, nil)
	verified, err := domainResponse(reply, err, name, http.StatusOK)
	if err != nil {
		return nil, err
	}
	// Verification returns DNS checks for the parent only. Read back the selected destination.
	result, err := d.Get(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("verification submitted, could not read domain status: %w", err)
	}
	result.Checks = verified.Checks
	if id != "" {
		// An omitted prefix keeps the saved hostname or accepts the service default.
		expected := ""
		if prefix == "@" {
			expected = name
		} else if prefix != "" {
			expected = prefix + "." + name
		}
		if result.Entrance == nil || !ValidDomain(result.Entrance.Hostname) || result.Entrance.CRID != id || (expected != "" && result.Entrance.Hostname != expected) {
			return nil, fmt.Errorf("%w: sign-in destination not confirmed, check qurl domains get", qurl.ErrInvalidAPIResponse)
		}
	}
	return result, nil
}

func domainResponse(reply *restReply, err error, name string, status int) (*Domain, error) {
	if err != nil {
		return nil, err
	}
	if reply.status != status {
		return nil, reply.problem()
	}
	var env struct {
		Data Domain `json:"data"`
	}
	if json.Unmarshal(reply.body, &env) != nil || env.Data.Domain != name || env.Data.Status == "" {
		return nil, fmt.Errorf("%w: domain not confirmed", qurl.ErrInvalidAPIResponse)
	}
	return &env.Data, nil
}

// Map sets a resource domain or clears it when name is empty.
func (d *Domains) Map(ctx context.Context, id, name string) (*DomainMapping, error) {
	id, path, err := deviceGrantsPath(id)
	if err != nil {
		return nil, err
	}
	reply, err := d.c.doRESTOnce(ctx, http.MethodPatch, path, map[string]string{"custom_domain": name})
	if err != nil {
		return nil, err
	}
	if reply.status != http.StatusOK {
		return nil, reply.problem()
	}
	var env struct {
		Data struct {
			DomainMapping
			ResourceID string `json:"resource_id"`
		} `json:"data"`
	}
	if json.Unmarshal(reply.body, &env) != nil || env.Data.Domain != name {
		return nil, fmt.Errorf("%w: update accepted but resource domain not confirmed, check resource settings before retrying", qurl.ErrInvalidAPIResponse)
	}
	if err := validateSharingIdentity(id, &sharingRow{ResourceID: env.Data.ResourceID, CRID: env.Data.CRID}); err != nil {
		return nil, fmt.Errorf("update accepted but resource identity not confirmed: %w", err)
	}
	return &env.Data.DomainMapping, nil
}
