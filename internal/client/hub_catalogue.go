// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

// HubAddon is a curated add-on on Ankra Hub.
type HubAddon struct {
	Name             string  `json:"name"`
	DisplayName      string  `json:"display_name"`
	Description      *string `json:"description"`
	Category         *string `json:"category"`
	IconURL          *string `json:"icon_url"`
	WebsiteURL       *string `json:"website_url"`
	DocumentationURL *string `json:"documentation_url"`
}

// HubStackProfile is a stack profile its publisher made public.
type HubStackProfile struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Description       *string  `json:"description"`
	Category          string   `json:"category"`
	Tags              []string `json:"tags"`
	LogoURL           *string  `json:"logo_url"`
	CurrentVersion    int64    `json:"current_version"`
	PublisherName     string   `json:"publisher_name"`
	PublisherSlug     *string  `json:"publisher_slug"`
	PublisherIsAnkra  bool     `json:"publisher_is_ankra"`
	PublisherVerified bool     `json:"publisher_verified"`
	UpdatedAt         string   `json:"updated_at"`
}

// HubMCPServer is a curated MCP server on Ankra Hub.
type HubMCPServer struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	DocsURL     string `json:"docs_url"`
	Transport   string `json:"transport"`
	IsHosted    bool   `json:"is_hosted"`
}

// HubCatalogue is the public catalogue of Ankra Hub.
type HubCatalogue struct {
	GeneratedAt   string            `json:"generated_at"`
	Addons        []HubAddon        `json:"addons"`
	StackProfiles []HubStackProfile `json:"stack_profiles"`
	MCPServers    []HubMCPServer    `json:"mcp_servers"`
}

// GetHubCatalogue reads the catalogue; 404 while Ankra Hub is off.
func (client *Client) GetHubCatalogue(ctx context.Context) (*HubCatalogue, error) {
	var catalogue HubCatalogue
	if requestError := client.doRequest(ctx, http.MethodGet, "/api/v1/hub/catalogue", nil, &catalogue); requestError != nil {
		return nil, requestError
	}
	return &catalogue, nil
}
