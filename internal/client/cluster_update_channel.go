// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
)

// Kubernetes update channels of a self-managed cluster. The channel decides
// which Kubernetes version the platform recommends for the cluster; storing
// it starts no upgrade.
const (
	KubernetesUpdateChannelStable    = "stable"
	KubernetesUpdateChannelFast      = "fast"
	KubernetesUpdateChannelCandidate = "candidate"
)

// KubernetesUpdateChannels lists every channel, in the platform's order.
var KubernetesUpdateChannels = []string{
	KubernetesUpdateChannelStable,
	KubernetesUpdateChannelFast,
	KubernetesUpdateChannelCandidate,
}

// ClusterUpdateChannel is the answer of PUT
// /api/v1/clusters/{lane}/{cluster_id}/update-channel.
type ClusterUpdateChannel struct {
	ClusterID string `json:"cluster_id"`
	Channel   string `json:"channel"`
}

// ClusterUpgradeRecommendation is the part of GET
// /api/v1/clusters/{lane}/{cluster_id}/upgrade-recommendation the provider
// records: the cluster's channel and the version that channel recommends,
// nil when the cluster is up to date or nothing newer is eligible.
type ClusterUpgradeRecommendation struct {
	ClusterID          string  `json:"cluster_id"`
	Channel            string  `json:"channel"`
	CurrentVersion     string  `json:"current_version"`
	RecommendedVersion *string `json:"recommended_version"`
	IsUpToDate         bool    `json:"is_up_to_date"`
	Reason             string  `json:"reason"`
}

type clusterUpdateChannelRequest struct {
	Channel string `json:"channel"`
}

func clusterUpdateChannelPath(lane, clusterID, leaf string) string {
	return "/api/v1/clusters/" + url.PathEscape(lane) + "/" + url.PathEscape(clusterID) + "/" + leaf
}

// SetClusterUpdateChannel stores the cluster's Kubernetes update channel.
// The platform answers 404 while the organisation's
// kubernetes_update_channels flag is off.
func (client *Client) SetClusterUpdateChannel(ctx context.Context, lane, clusterID, channel string) (ClusterUpdateChannel, error) {
	var response ClusterUpdateChannel
	path := clusterUpdateChannelPath(lane, clusterID, "update-channel")
	if requestError := client.doRequest(ctx, http.MethodPut, path, clusterUpdateChannelRequest{Channel: channel}, &response); requestError != nil {
		return ClusterUpdateChannel{}, requestError
	}
	return response, nil
}

// GetClusterUpgradeRecommendation reads the cluster's channel and the
// upgrade it recommends. It writes nothing on the platform. The platform
// answers 404 while the organisation's kubernetes_update_channels flag is
// off.
func (client *Client) GetClusterUpgradeRecommendation(ctx context.Context, lane, clusterID string) (ClusterUpgradeRecommendation, error) {
	var response ClusterUpgradeRecommendation
	path := clusterUpdateChannelPath(lane, clusterID, "upgrade-recommendation")
	if requestError := client.doRequest(ctx, http.MethodGet, path, nil, &response); requestError != nil {
		return ClusterUpgradeRecommendation{}, requestError
	}
	return response, nil
}
