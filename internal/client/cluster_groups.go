// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

const clusterGroupsPath = "/api/v1/org/organisation/cluster-groups"

// Membership modes of a cluster group.
const (
	ClusterGroupStatic  = "static"
	ClusterGroupDynamic = "dynamic"
)

// ClusterGroup is a named set of clusters roles can be assigned over: a
// static one lists its clusters, a dynamic one selects them.
type ClusterGroup struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Slug           string            `json:"slug"`
	Description    string            `json:"description"`
	MembershipMode string            `json:"membership_mode"`
	Selector       map[string]string `json:"selector"`
}

// ClusterGroupCreate is the create body.
type ClusterGroupCreate struct {
	Name           string            `json:"name"`
	Slug           string            `json:"slug"`
	Description    string            `json:"description"`
	MembershipMode string            `json:"membership_mode"`
	Selector       map[string]string `json:"selector,omitempty"`
}

// ListClusterGroups lists the organisation's cluster groups.
func (client *Client) ListClusterGroups(ctx context.Context) ([]ClusterGroup, error) {
	var listing struct {
		Groups []ClusterGroup `json:"groups"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, clusterGroupsPath, nil, &listing); requestError != nil {
		return nil, requestError
	}
	return listing.Groups, nil
}

// CreateClusterGroup creates a cluster group, without members when it is
// static.
func (client *Client) CreateClusterGroup(ctx context.Context, request ClusterGroupCreate) (*ClusterGroup, error) {
	var group ClusterGroup
	if requestError := client.doRequest(ctx, http.MethodPost, clusterGroupsPath, request, &group); requestError != nil {
		return nil, requestError
	}
	return &group, nil
}

// DeleteClusterGroup deletes a group and retires the role assignments made
// over it.
func (client *Client) DeleteClusterGroup(ctx context.Context, groupID string) error {
	return client.doRequest(ctx, http.MethodDelete, clusterGroupsPath+"/"+url.PathEscape(groupID), nil, nil)
}

// SetClusterGroupMembers replaces the clusters of a static group.
func (client *Client) SetClusterGroupMembers(ctx context.Context, groupID string, clusterIDs []string) error {
	return client.doRequest(ctx, http.MethodPut, clusterGroupsPath+"/"+url.PathEscape(groupID)+"/members",
		map[string]any{"cluster_ids": append([]string{}, clusterIDs...)}, nil)
}

// SetClusterGroupSelector gives a group a selector. A static group becomes a
// dynamic one and loses its members; there is no way back.
func (client *Client) SetClusterGroupSelector(ctx context.Context, groupID string, selector map[string]string) error {
	return client.doRequest(ctx, http.MethodPut, clusterGroupsPath+"/"+url.PathEscape(groupID)+"/selector",
		map[string]any{"selector": selector}, nil)
}

// GetClusterGroupMembers reads the clusters a group covers now. The platform
// answers only a personal, unscoped token here; any other is refused with a
// 403 even when it may manage the group.
func (client *Client) GetClusterGroupMembers(ctx context.Context, groupID string) ([]string, error) {
	var membership struct {
		ClusterIDs []string `json:"cluster_ids"`
	}
	if requestError := client.doRequest(ctx, http.MethodGet, clusterGroupsPath+"/"+url.PathEscape(groupID)+"/membership", nil, &membership); requestError != nil {
		return nil, requestError
	}
	return append([]string{}, membership.ClusterIDs...), nil
}
