// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

const domainLandingPagePath = "/api/v1/org/domains/landing-page"

// DomainLandingButton is a button of a custom landing page.
type DomainLandingButton struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// DomainLandingSettings is what the organisation's domains show until they
// point somewhere.
type DomainLandingSettings struct {
	Mode           string                `json:"mode"`
	Headline       string                `json:"headline"`
	Paragraph      string                `json:"paragraph"`
	Buttons        []DomainLandingButton `json:"buttons"`
	Accent         *string               `json:"accent"`
	PoweredByAnkra bool                  `json:"powered_by_ankra"`
	PagesSite      *string               `json:"pages_site"`
}

// StoredDomainLandingSettings is the settings as stored. UpdatedAt is nil
// while the organisation never saved any.
type StoredDomainLandingSettings struct {
	DomainLandingSettings
	Logo *struct {
		ContentType string `json:"content_type"`
		SHA256      string `json:"sha256"`
	} `json:"logo"`
	UpdatedAt *string `json:"updated_at"`
}

// GetDomainLandingSettings reads the landing page settings.
func (client *Client) GetDomainLandingSettings(ctx context.Context) (*StoredDomainLandingSettings, error) {
	var answer struct {
		Settings StoredDomainLandingSettings `json:"settings"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, domainLandingPagePath, nil, &answer); requestError != nil {
		return nil, requestError
	}
	return &answer.Settings, nil
}

// SetDomainLandingSettings replaces the landing page settings; the logo stays.
func (client *Client) SetDomainLandingSettings(ctx context.Context, settings DomainLandingSettings) error {
	if settings.Buttons == nil {
		settings.Buttons = []DomainLandingButton{}
	}
	return client.doRequest(ctx, http.MethodPut, domainLandingPagePath, settings, nil)
}

// GetDomainLandingLogo reads the stored logo.
func (client *Client) GetDomainLandingLogo(ctx context.Context) ([]byte, error) {
	answer, requestError := client.stackProfileLogoRequest(ctx, http.MethodGet, domainLandingPagePath+"/logo", nil, "")
	if requestError != nil {
		return nil, requestError
	}
	return answer.body, nil
}

// SetDomainLandingLogo uploads the logo.
func (client *Client) SetDomainLandingLogo(ctx context.Context, image []byte, contentType string) error {
	_, requestError := client.stackProfileLogoRequest(ctx, http.MethodPut, domainLandingPagePath+"/logo", image, contentType)
	return requestError
}

// DeleteDomainLandingLogo removes the logo.
func (client *Client) DeleteDomainLandingLogo(ctx context.Context) error {
	return client.doRequest(ctx, http.MethodDelete, domainLandingPagePath+"/logo", nil, nil)
}
