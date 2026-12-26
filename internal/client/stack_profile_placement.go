// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
)

// StackProfileParameterBinding gives a parameter of a profile its value.
// Explicit marks an empty value as meant, not as left out.
type StackProfileParameterBinding struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Explicit bool   `json:"explicit,omitempty"`
}

// StackProfilePlacement is the rule that says which clusters a stack profile
// belongs on.
type StackProfilePlacement struct {
	Selector        map[string]string              `json:"selector"`
	MaximumClusters *int64                         `json:"max_clusters"`
	SpreadBy        *string                        `json:"spread_by"`
	Version         *int64                         `json:"version"`
	StackName       *string                        `json:"stack_name"`
	Parameters      []StackProfileParameterBinding `json:"parameters"`
}

// GetStackProfilePlacement reads the organisation's placement of the profile;
// 404 when it has none.
func (client *Client) GetStackProfilePlacement(ctx context.Context, profileID string) (*StackProfilePlacement, error) {
	var placement StackProfilePlacement
	if requestError := client.doRequest(ctx, http.MethodGet, stackProfilePath(profileID)+"/placement", nil, &placement); requestError != nil {
		return nil, requestError
	}
	return &placement, nil
}

// SetStackProfilePlacement creates the placement or replaces it as a whole.
func (client *Client) SetStackProfilePlacement(ctx context.Context, profileID string, placement StackProfilePlacement) (*StackProfilePlacement, error) {
	if placement.Parameters == nil {
		placement.Parameters = []StackProfileParameterBinding{}
	}
	var stored StackProfilePlacement
	if requestError := client.doRequest(ctx, http.MethodPut, stackProfilePath(profileID)+"/placement", placement, &stored); requestError != nil {
		return nil, requestError
	}
	return &stored, nil
}

// DeleteStackProfilePlacement removes the placement. Stacks deployed from the
// profile stay.
func (client *Client) DeleteStackProfilePlacement(ctx context.Context, profileID string) error {
	return client.doRequest(ctx, http.MethodDelete, stackProfilePath(profileID)+"/placement", nil, nil)
}
