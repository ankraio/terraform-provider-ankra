// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// SSOConnection is an organisation's identity provider and its policy. The
// platform never answers the client secret.
type SSOConnection struct {
	ID                    string   `json:"id"`
	Issuer                string   `json:"issuer"`
	ClientID              string   `json:"client_id"`
	IsEnabled             bool     `json:"is_enabled"`
	Enforcement           string   `json:"enforcement"`
	JITEnabled            bool     `json:"jit_enabled"`
	JITDefaultRole        string   `json:"jit_default_role"`
	ReverifyIntervalHours int64    `json:"reverify_interval_hours"`
	BreakGlassUserIDs     []string `json:"break_glass_user_ids"`
	LastLoginAt           *string  `json:"last_login_at"`
}

// SSODomain is an email domain the organisation claimed for its connection.
type SSODomain struct {
	ID                      string `json:"id"`
	Domain                  string `json:"domain"`
	VerificationRecordName  string `json:"verification_record_name"`
	VerificationRecordValue string `json:"verification_record_value"`
	IsVerified              bool   `json:"is_verified"`
}

// SSOGroupMapping ties a group of the identity provider to a role.
type SSOGroupMapping struct {
	Group string `json:"group"`
	Role  string `json:"role"`
}

// SSOSettings is an organisation's whole single sign-on document. Connection
// is nil while none is configured.
type SSOSettings struct {
	IsAvailable          bool              `json:"is_available"`
	Connection           *SSOConnection    `json:"connection"`
	Domains              []SSODomain       `json:"domains"`
	GroupMappings        []SSOGroupMapping `json:"group_mappings"`
	RedirectURI          string            `json:"redirect_uri"`
	SignInURL            *string           `json:"sign_in_url"`
	GovernedMemberCount  int64             `json:"governed_member_count"`
	SuspendedMemberCount int64             `json:"suspended_member_count"`
}

// SSOPolicy is who the connection admits and how strictly.
type SSOPolicy struct {
	IsEnabled             bool     `json:"is_enabled"`
	Enforcement           string   `json:"enforcement"`
	JITEnabled            bool     `json:"jit_enabled"`
	JITDefaultRole        string   `json:"jit_default_role"`
	ReverifyIntervalHours int64    `json:"reverify_interval_hours"`
	BreakGlassUserIDs     []string `json:"break_glass_user_ids"`
}

func (client *Client) requestSSO(ctx context.Context, method, path string, body any) (*SSOSettings, error) {
	organisationID, currentError := client.CurrentOrganisationID(ctx)
	if currentError != nil {
		return nil, currentError
	}
	var settings SSOSettings
	if requestError := client.doRequest(ctx, method, organisationPath+"/"+url.PathEscape(organisationID)+"/sso"+path, body, &settings); requestError != nil {
		return nil, requestError
	}
	return &settings, nil
}

// GetSSOSettings reads the organisation's single sign-on settings.
func (client *Client) GetSSOSettings(ctx context.Context) (*SSOSettings, error) {
	return client.requestSSO(ctx, http.MethodGet, "", nil)
}

// SaveSSOConnection creates the connection, or sends the secret of the one
// the organisation has. The platform refuses an API token that changes the
// issuer or the client ID of an existing connection.
func (client *Client) SaveSSOConnection(ctx context.Context, issuer, clientID, clientSecret string) (*SSOSettings, error) {
	return client.requestSSO(ctx, http.MethodPut, "", map[string]string{"issuer": issuer, "client_id": clientID, "client_secret": clientSecret})
}

// SetSSOPolicy sets every policy field.
func (client *Client) SetSSOPolicy(ctx context.Context, policy SSOPolicy) (*SSOSettings, error) {
	return client.requestSSO(ctx, http.MethodPatch, "", policy)
}

// DeleteSSOConnection removes the connection, its domains and its mappings,
// and releases the accounts that exist only through it.
func (client *Client) DeleteSSOConnection(ctx context.Context) error {
	_, deleteError := client.requestSSO(ctx, http.MethodDelete, "", nil)
	return deleteError
}

// AddSSODomain claims an email domain. Claiming one twice changes nothing.
func (client *Client) AddSSODomain(ctx context.Context, domain string) (*SSOSettings, error) {
	return client.requestSSO(ctx, http.MethodPost, "/domains", map[string]string{"domain": domain})
}

// VerifySSODomain looks for the domain's DNS record.
func (client *Client) VerifySSODomain(ctx context.Context, domainID string) (*SSOSettings, error) {
	return client.requestSSO(ctx, http.MethodPost, "/domains/"+url.PathEscape(domainID)+"/verify", nil)
}

// RemoveSSODomain drops a claimed domain.
func (client *Client) RemoveSSODomain(ctx context.Context, domainID string) error {
	_, deleteError := client.requestSSO(ctx, http.MethodDelete, "/domains/"+url.PathEscape(domainID), nil)
	return deleteError
}

// SetSSOGroupMappings replaces every group mapping.
func (client *Client) SetSSOGroupMappings(ctx context.Context, mappings []SSOGroupMapping) (*SSOSettings, error) {
	return client.requestSSO(ctx, http.MethodPut, "/group-mappings", map[string][]SSOGroupMapping{"mappings": append([]SSOGroupMapping{}, mappings...)})
}
