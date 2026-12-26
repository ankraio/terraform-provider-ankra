// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// DNSDomain is one DNS zone the organisation reaches, whichever provider
// holds it.
type DNSDomain struct {
	Name           string  `json:"name"`
	Provider       string  `json:"provider"`
	Scope          string  `json:"scope"`
	ClusterID      *string `json:"cluster_id"`
	ClusterName    *string `json:"cluster_name"`
	CredentialName *string `json:"credential_name"`
	ZoneID         *string `json:"zone_id"`
	State          string  `json:"state"`
	RecordAccess   string  `json:"record_access"`
	ExternalDNS    bool    `json:"external_dns"`
}

// DNSDomainError is one provider the listing could not read. Its zones are
// unknown, not absent.
type DNSDomainError struct {
	Provider string `json:"provider"`
	Detail   string `json:"detail"`
}

// DNSDomainListing is every zone the organisation reaches and the providers
// that could not be read.
type DNSDomainListing struct {
	Items  []DNSDomain      `json:"items"`
	Errors []DNSDomainError `json:"errors"`
}

// ListDNSDomains lists the DNS zones the organisation reaches across every
// provider. An empty provider lists all of them; clusterID keeps only the
// zones of that cluster.
func (client *Client) ListDNSDomains(ctx context.Context, provider string, clusterID string) (*DNSDomainListing, error) {
	query := url.Values{}
	if provider != "" {
		query.Set("provider", provider)
	}
	if clusterID != "" {
		query.Set("cluster_id", clusterID)
	}
	path := "/api/v1/org/dns/domains"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var listing DNSDomainListing
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &listing); requestError != nil {
		return nil, requestError
	}
	return &listing, nil
}
