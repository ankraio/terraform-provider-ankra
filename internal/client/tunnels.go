// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

const tunnelsPath = "/api/v1/org/tunnels"

// TunnelHostname is one public hostname of a tunnel and the URL its connector
// forwards it to.
type TunnelHostname struct {
	Hostname  string `json:"hostname"`
	OriginURL string `json:"origin_url"`
}

// TunnelConnector is one connector connected to a tunnel now.
type TunnelConnector struct {
	Name        string `json:"name"`
	Remote      string `json:"remote"`
	ConnectedAt string `json:"connected_at"`
}

// TunnelInstall is what a connector runs with. Image is nil while no image is
// published.
type TunnelInstall struct {
	RelayAddress string  `json:"relay_address"`
	Image        *string `json:"image"`
}

// Tunnel is an Ankra Tunnel of the organisation. ManagedClusterID is set when
// Ankra runs it for a cluster, which makes it read-only.
type Tunnel struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Status           string            `json:"status"`
	Hostnames        []TunnelHostname  `json:"hostnames"`
	Connectors       []TunnelConnector `json:"connectors"`
	LastConnectedAt  *string           `json:"last_connected_at"`
	Install          TunnelInstall     `json:"install"`
	ManagedClusterID *string           `json:"managed_cluster_id"`
}

// TunnelMinted is a tunnel with a newly minted token, the only time the
// platform returns it.
type TunnelMinted struct {
	Tunnel Tunnel `json:"tunnel"`
	Token  string `json:"token"`
}

// TunnelCreate is the body that creates a tunnel.
type TunnelCreate struct {
	Name      string           `json:"name"`
	Hostnames []TunnelHostname `json:"hostnames"`
}

// TunnelUpdate changes a tunnel. A nil field stays as it is; Hostnames is the
// complete list.
type TunnelUpdate struct {
	Name      *string           `json:"name,omitempty"`
	Hostnames *[]TunnelHostname `json:"hostnames,omitempty"`
}

var (
	errTunnelMissing      = errors.New("the platform's answer carried no tunnel")
	errTunnelTokenMissing = errors.New("the platform's answer carried no token")
	errTunnelPageRepeated = errors.New("the platform repeated a page of tunnels, so the list would be incomplete")
)

// ListTunnels reads every page of the organisation's tunnels.
func (client *Client) ListTunnels(ctx context.Context) ([]Tunnel, error) {
	tunnels := []Tunnel{}
	seenCursors := map[string]bool{}
	path := tunnelsPath
	for {
		var page struct {
			Items      []Tunnel `json:"items"`
			NextCursor *string  `json:"next_cursor"`
		}
		if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &page); requestError != nil {
			return nil, requestError
		}
		tunnels = append(tunnels, page.Items...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return tunnels, nil
		}
		if seenCursors[*page.NextCursor] {
			return nil, errTunnelPageRepeated
		}
		seenCursors[*page.NextCursor] = true
		path = tunnelsPath + "?cursor=" + url.QueryEscape(*page.NextCursor)
	}
}

func (client *Client) exchangeTunnel(ctx context.Context, method string, tunnelID string, body any) (*Tunnel, error) {
	var answer struct {
		Tunnel Tunnel `json:"tunnel"`
	}
	if requestError := client.doRequest(ctx, method, tunnelsPath+"/"+url.PathEscape(tunnelID), body, &answer); requestError != nil {
		return nil, requestError
	}
	if answer.Tunnel.ID == "" {
		return nil, errTunnelMissing
	}
	return &answer.Tunnel, nil
}

// GetTunnel reads one tunnel.
func (client *Client) GetTunnel(ctx context.Context, tunnelID string) (*Tunnel, error) {
	return client.exchangeTunnel(ctx, http.MethodGet, tunnelID, nil)
}

// UpdateTunnel changes a tunnel's name, its complete hostname list, or both.
func (client *Client) UpdateTunnel(ctx context.Context, tunnelID string, update TunnelUpdate) (*Tunnel, error) {
	return client.exchangeTunnel(ctx, http.MethodPatch, tunnelID, update)
}

// DeleteTunnel deletes a tunnel and ends its token.
func (client *Client) DeleteTunnel(ctx context.Context, tunnelID string) error {
	return client.doRequest(ctx, http.MethodDelete, tunnelsPath+"/"+url.PathEscape(tunnelID), nil, nil)
}

func (client *Client) mintTunnel(ctx context.Context, path string, body any) (*TunnelMinted, error) {
	var minted TunnelMinted
	if requestError := client.doRequest(ctx, http.MethodPost, path, body, &minted); requestError != nil {
		return nil, requestError
	}
	if minted.Tunnel.ID == "" {
		return nil, errTunnelMissing
	}
	if minted.Token == "" {
		return nil, errTunnelTokenMissing
	}
	return &minted, nil
}

// CreateTunnel creates a tunnel and mints its token.
func (client *Client) CreateTunnel(ctx context.Context, create TunnelCreate) (*TunnelMinted, error) {
	return client.mintTunnel(ctx, tunnelsPath, create)
}

// RotateTunnelToken mints a new token; the platform stops accepting the old
// one.
func (client *Client) RotateTunnelToken(ctx context.Context, tunnelID string) (*TunnelMinted, error) {
	return client.mintTunnel(ctx, tunnelsPath+"/"+url.PathEscape(tunnelID)+"/token/rotate", nil)
}
