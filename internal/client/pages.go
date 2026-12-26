// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

const (
	pagesSitesPath = "/api/v1/org/pages/sites"
	pagesRulesPath = "/api/v1/org/pages/rules"
)

// Codes of the Ankra Pages refusals the provider acts on.
const (
	PagesCodeCustomDomainsUnavailable = "pages_custom_domains_unavailable"
	PagesCodeSharingUnavailable       = "pages_sharing_unavailable"
	PagesCodeGrantExists              = "pages_grant_exists"
	PagesCodeDomainClaimed            = "pages_domain_claimed"
	PagesCodeDomainNotServing         = "pages_domain_not_serving"
)

// PagesRefusal answers the code and the sentence of an Ankra Pages refusal;
// ok is false for any other error.
func PagesRefusal(requestError error) (code, message string, ok bool) {
	var apiError *APIError
	if !errors.As(requestError, &apiError) {
		return "", "", false
	}
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(apiError.Body), &body) != nil || body.Code == "" {
		return "", "", false
	}
	return body.Code, body.Message, true
}

// PagesSiteAccess is who opens a site and from where.
type PagesSiteAccess struct {
	Mode            string   `json:"mode"`
	AllowedNetworks []string `json:"allowed_networks"`
}

// PagesSite is an Ankra Pages site.
type PagesSite struct {
	Name   string          `json:"name"`
	Access PagesSiteAccess `json:"access"`
}

// PagesDNSRecord is a record the organisation publishes for a custom domain.
type PagesDNSRecord struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Purpose string `json:"purpose"`
}

// PagesCustomDomain is a custom hostname of a site.
type PagesCustomDomain struct {
	Hostname   string           `json:"hostname"`
	IsApex     bool             `json:"is_apex"`
	Status     string           `json:"status"`
	State      string           `json:"state"`
	URL        string           `json:"url"`
	DNSRecords []PagesDNSRecord `json:"dns_records"`
	IsPrimary  bool             `json:"is_primary"`
}

// PagesSiteHeaders is what browsers and search engines are told of a site.
type PagesSiteHeaders struct {
	IsIndexingAllowed bool `json:"is_indexing_allowed"`
	IsFramingAllowed  bool `json:"is_framing_allowed"`
}

// PagesGrantSubject is who a site is shared with: exactly the field of its
// kind is set.
type PagesGrantSubject struct {
	Kind      string `json:"kind"`
	UserID    string `json:"user_id,omitempty"`
	Role      string `json:"role,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Group     string `json:"group,omitempty"`
	Email     string `json:"email,omitempty"`
	Domain    string `json:"domain,omitempty"`
	Name      string `json:"name,omitempty"`
}

// PagesGrant is one subject a site is shared with.
type PagesGrant struct {
	PagesGrantSubject
	ID       string  `json:"id"`
	MemberID string  `json:"member_id"`
	EndsAt   *string `json:"ends_at"`
	HasEnded bool    `json:"has_ended"`
}

// PagesRules is the organisation's rules for all of its sites.
type PagesRules struct {
	PublicBy         string   `json:"public_by"`
	GuestsBy         string   `json:"guests_by"`
	GuestDomains     []string `json:"guest_domains"`
	GuestLongestDays int64    `json:"guest_longest_days"`
	UnholdBy         string   `json:"unhold_by"`
	Networks         []string `json:"networks"`
	DefaultAudience  string   `json:"default_audience"`
}

// PagesRulesAnswer is the rules, their version and what breaks them.
type PagesRulesAnswer struct {
	Rules    PagesRules `json:"rules"`
	Version  int64      `json:"version"`
	InForce  bool       `json:"in_force"`
	Breaking struct {
		Sites []struct {
			Name string `json:"name"`
		} `json:"sites"`
		Guests []struct {
			Site    string `json:"site"`
			Subject string `json:"subject"`
		} `json:"guests"`
		ClosedSites []struct {
			Name string `json:"name"`
		} `json:"closed_sites"`
	} `json:"breaking"`
}

func pagesSitePath(siteName string) string {
	return pagesSitesPath + "/" + url.PathEscape(siteName)
}

func pagesDomainPath(siteName, hostname string) string {
	return pagesSitePath(siteName) + "/domains/" + url.PathEscape(hostname)
}

// GetPagesSite reads one site.
func (client *Client) GetPagesSite(ctx context.Context, siteName string) (*PagesSite, error) {
	var site PagesSite
	if requestError := client.doRequest(ctx, http.MethodGet, pagesSitePath(siteName), nil, &site); requestError != nil {
		return nil, requestError
	}
	return &site, nil
}

// SetPagesSiteNetworks replaces the networks a site opens from; an empty list
// opens it from anywhere the organisation's rules allow.
func (client *Client) SetPagesSiteNetworks(ctx context.Context, siteName string, networks []string) error {
	return client.doRequest(ctx, http.MethodPut, pagesSitePath(siteName)+"/networks", map[string][]string{"allowed_networks": append([]string{}, networks...)}, nil)
}

// GetPagesSiteHeaders reads a site's header settings.
func (client *Client) GetPagesSiteHeaders(ctx context.Context, siteName string) (*PagesSiteHeaders, error) {
	var headers PagesSiteHeaders
	if requestError := client.doRequest(ctx, http.MethodGet, pagesSitePath(siteName)+"/headers", nil, &headers); requestError != nil {
		return nil, requestError
	}
	return &headers, nil
}

// SetPagesSiteHeaders sets both of a site's header settings.
func (client *Client) SetPagesSiteHeaders(ctx context.Context, siteName string, headers PagesSiteHeaders) error {
	return client.doRequest(ctx, http.MethodPut, pagesSitePath(siteName)+"/headers", headers, nil)
}

// ListPagesCustomDomains reads a site's custom hostnames.
func (client *Client) ListPagesCustomDomains(ctx context.Context, siteName string) ([]PagesCustomDomain, error) {
	var listed struct {
		Items []PagesCustomDomain `json:"items"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, pagesSitePath(siteName)+"/domains", nil, &listed); requestError != nil {
		return nil, requestError
	}
	return listed.Items, nil
}

// AddPagesCustomDomain claims a hostname for the site.
func (client *Client) AddPagesCustomDomain(ctx context.Context, siteName, hostname string) (*PagesCustomDomain, error) {
	var domain PagesCustomDomain
	if requestError := client.doRequest(ctx, http.MethodPost, pagesSitePath(siteName)+"/domains", map[string]string{"hostname": hostname}, &domain); requestError != nil {
		return nil, requestError
	}
	return &domain, nil
}

// RemovePagesCustomDomain takes a hostname off the site.
func (client *Client) RemovePagesCustomDomain(ctx context.Context, siteName, hostname string) error {
	return client.doRequest(ctx, http.MethodDelete, pagesDomainPath(siteName, hostname), nil, nil)
}

// SetPagesPrimaryDomain sends the visitors of the site's other addresses to
// the hostname.
func (client *Client) SetPagesPrimaryDomain(ctx context.Context, siteName, hostname string) error {
	return client.doRequest(ctx, http.MethodPut, pagesDomainPath(siteName, hostname)+"/primary", nil, nil)
}

// ClearPagesPrimaryDomain stops sending the site's visitors to the hostname.
func (client *Client) ClearPagesPrimaryDomain(ctx context.Context, siteName, hostname string) error {
	return client.doRequest(ctx, http.MethodDelete, pagesDomainPath(siteName, hostname)+"/primary", nil, nil)
}

// ListPagesGrants reads who a site is shared with.
func (client *Client) ListPagesGrants(ctx context.Context, siteName string) ([]PagesGrant, error) {
	var sharing struct {
		Grants []PagesGrant `json:"grants"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, pagesSitePath(siteName)+"/sharing", nil, &sharing); requestError != nil {
		return nil, requestError
	}
	return sharing.Grants, nil
}

// AddPagesGrant shares a site with one subject. A nil endsAt never ends.
func (client *Client) AddPagesGrant(ctx context.Context, siteName string, subject PagesGrantSubject, endsAt *string, isNotified bool) (*PagesGrant, error) {
	var added struct {
		Grants []PagesGrant `json:"grants"`
	}
	body := map[string]any{"subjects": []PagesGrantSubject{subject}, "ends_at": endsAt, "notify": isNotified}
	if requestError := client.doRequest(ctx, http.MethodPost, pagesSitePath(siteName)+"/grants", body, &added); requestError != nil {
		return nil, requestError
	}
	if len(added.Grants) != 1 {
		return nil, errors.New("the platform did not answer the grant it added")
	}
	return &added.Grants[0], nil
}

// SetPagesGrantEnd changes when a grant ends; nil never ends.
func (client *Client) SetPagesGrantEnd(ctx context.Context, siteName, grantID string, endsAt *string) error {
	return client.doRequest(ctx, http.MethodPatch, pagesSitePath(siteName)+"/grants/"+url.PathEscape(grantID), map[string]*string{"ends_at": endsAt}, nil)
}

// RemovePagesGrant stops sharing a site with a grant's subject.
func (client *Client) RemovePagesGrant(ctx context.Context, siteName, grantID string) error {
	return client.doRequest(ctx, http.MethodDelete, pagesSitePath(siteName)+"/grants/"+url.PathEscape(grantID), nil, nil)
}

// GetPagesRules reads the organisation's rules.
func (client *Client) GetPagesRules(ctx context.Context) (*PagesRulesAnswer, error) {
	var answer PagesRulesAnswer
	if requestError := client.doRequest(ctx, http.MethodGet, pagesRulesPath, nil, &answer); requestError != nil {
		return nil, requestError
	}
	return &answer, nil
}

// SetPagesRule changes one rule, made against the version given.
func (client *Client) SetPagesRule(ctx context.Context, key string, value any, expectedVersion int64) (*PagesRulesAnswer, error) {
	var answer PagesRulesAnswer
	body := map[string]any{"key": key, "value": value, "expected_version": expectedVersion}
	if requestError := client.doRequest(ctx, http.MethodPut, pagesRulesPath, body, &answer); requestError != nil {
		return nil, requestError
	}
	return &answer, nil
}
